package main

import (
	"context"
	"errors"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"syscall"
	"time"

	"go.mau.fi/whatsmeow"
	"golang.org/x/sys/windows"
	"whatsmsn/internal/bridge"
)

// WLM 8117 registers its Messenger automation component for 32-bit callers.
// MyProperty(2) imports a local file; the getter returns Messenger's own copy.
// Neither the account name nor the temporary path is interpolated as code.
const selectDisplayPicture = `$ErrorActionPreference = 'Stop'
try {
    $principal = [Security.Principal.WindowsPrincipal]::new([Security.Principal.WindowsIdentity]::GetCurrent())
    if ($principal.IsInRole([Security.Principal.WindowsBuiltInRole]::Administrator)) { exit 1 }
    $session = (Get-Process -Id $PID).SessionId
    if (!(Get-Process msnmsgr -ErrorAction SilentlyContinue | Where-Object SessionId -eq $session)) { exit 1 }
    $m = New-Object -ComObject Messenger.UIAutomation
    while ([int]$m.MyStatus -le 1) { Start-Sleep -Milliseconds 250 }
    if ($m.MySigninName -ine $env:MSNZAP_TILE_ACCOUNT) { exit 1 }
    $m.GetType().InvokeMember('MyProperty', [Reflection.BindingFlags]::SetProperty, $null, $m, @([int]2, $env:MSNZAP_TILE_FILE))
    $selected = [string]$m.MyProperty(2)
    if (![IO.Path]::IsPathRooted($selected) -or $selected -ieq $env:MSNZAP_TILE_FILE) { exit 1 }
} catch { exit 1 }
exit 0`

func ownerPictureOnSignIn(h *bridge.Hub, email string) func(context.Context) {
	return func(ctx context.Context) {
		for {
			data, err := h.OwnPhoto(ctx)
			if errors.Is(err, whatsmeow.ErrNotLoggedIn) {
				// The user can sign in to WLM before scanning the WhatsApp QR.
				select {
				case <-ctx.Done():
					return
				case <-time.After(5 * time.Second):
					continue
				}
			}
			if err == nil && len(data) != 0 {
				err = importOwnerPicture(ctx, data, func(ctx context.Context, file string) error {
					system, err := windows.GetSystemDirectory()
					if err != nil {
						return err
					}
					ps := filepath.Join(filepath.Dir(system), "SysWOW64", "WindowsPowerShell", "v1.0", "powershell.exe")
					ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
					defer cancel()
					cmd := exec.CommandContext(ctx, ps, "-NoProfile", "-NonInteractive", "-Command", selectDisplayPicture)
					cmd.Env = append(cmd.Environ(), "MSNZAP_TILE_ACCOUNT="+email, "MSNZAP_TILE_FILE="+file)
					cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: windows.CREATE_NO_WINDOW}
					return cmd.Run()
				})
				if err == nil {
					log.Print("Messenger accepted the local account display picture.")
				}
			}
			if err != nil && ctx.Err() == nil {
				log.Print("Could not select the account display picture. Use the private history page to select it manually.")
			}
			return
		}
	}
}

func importOwnerPicture(ctx context.Context, data []byte, apply func(context.Context, string) error) (err error) {
	if err := ctx.Err(); err != nil {
		return err
	}
	file, err := os.CreateTemp("", "msnzap-*.png")
	if err != nil {
		return err
	}
	defer func() { err = errors.Join(err, os.Remove(file.Name())) }()
	_, err = file.Write(data)
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return apply(ctx, file.Name())
}
