// The installed GUI entry point starts PowerShell without allocating a console.
// -WindowStyle Hidden alone can briefly open a Windows Terminal tab.
package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"syscall"

	"golang.org/x/sys/windows"
)

func main() {
	if err := launch(); err != nil {
		text, _ := windows.UTF16PtrFromString("Could not start MSNZap. Check %LOCALAPPDATA%\\WhatsMSN\\launcher.log.\n\n" + err.Error())
		title, _ := windows.UTF16PtrFromString("MSNZap")
		windows.MessageBox(0, text, title, windows.MB_ICONERROR)
		os.Exit(1)
	}
}

func launch() error {
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	system, err := windows.GetSystemDirectory()
	if err != nil {
		return err
	}
	mode := "-Launcher"
	if len(os.Args) == 2 && os.Args[1] == "-Autostart" {
		mode = "-Autostart"
	}
	cmd := exec.Command(filepath.Join(system, `WindowsPowerShell\v1.0\powershell.exe`),
		"-NoProfile", "-NonInteractive", "-ExecutionPolicy", "Bypass", "-File",
		filepath.Join(filepath.Dir(exe), "Start-WhatsMSN.ps1"), mode)
	cmd.SysProcAttr = &syscall.SysProcAttr{CreationFlags: windows.CREATE_NO_WINDOW}
	return cmd.Run()
}
