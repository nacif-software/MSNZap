package main

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"path/filepath"
)

func logHint() string { return "~/Library/Application Support/MSNZap/launcher.log" }

func locate() (app, error) {
	exe, err := os.Executable()
	if err != nil {
		return app{}, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return app{}, err
	}
	base, err := os.UserConfigDir()
	if err != nil {
		return app{}, err
	}
	a := app{resources: filepath.Join(filepath.Dir(filepath.Dir(exe)), "Resources"), support: filepath.Join(base, "MSNZap")}
	a.prefix = filepath.Join(a.support, "wine")
	return a, os.MkdirAll(a.support, 0700)
}

func (a app) preflight() error {
	if exec.Command("/usr/bin/arch", "-x86_64", "/usr/bin/true").Run() != nil {
		return errors.New("O MSNZap precisa do Rosetta. Abra o Terminal e execute: softwareupdate --install-rosetta\n\nMSNZap needs Rosetta. Open Terminal and run: softwareupdate --install-rosetta")
	}
	return nil
}

func (a app) platformEnv() []string {
	return []string{
		"MVK_CONFIG_LOG_LEVEL=0",
		"GST_PLUGIN_SYSTEM_PATH_1_0=" + a.path("gstreamer"),
		"GST_REGISTRY_1_0=" + filepath.Join(a.support, "gstreamer-registry.bin"),
	}
}

func platformDLLOverrides() []string { return nil }

func (a app) setupNote(message string) *exec.Cmd {
	return exec.Command("/usr/bin/osascript", "-e", "on run argv", "-e",
		`display dialog (item 1 of argv) with title "MSNZap" buttons {"Cancelar / Cancel"} with icon POSIX file (item 2 of argv)`,
		"-e", "end run", message, a.path("MSNZap.icns"))
}

func alert(message string) {
	_ = exec.Command("/usr/bin/osascript", "-e", "on run argv", "-e",
		`display dialog (item 1 of argv) with title "MSNZap" buttons {"OK"} default button 1 with icon stop`, "-e", "end run", message).Run()
}

func (a app) messengerCommand(ctx context.Context) *exec.Cmd {
	cmd := a.wine(ctx, "msnmsgr.exe")
	cmd.Dir = filepath.Join(a.prefix, rankedDir)
	return cmd
}
