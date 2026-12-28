package main

import (
	"context"
	"errors"
	"fmt"
	"log"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func dataHome() (string, error) {
	if dir := os.Getenv("XDG_DATA_HOME"); dir != "" {
		return dir, nil
	}
	home, err := os.UserHomeDir()
	return filepath.Join(home, ".local/share"), err
}

func logHint() string {
	base, _ := dataHome()
	return filepath.Join(base, "MSNZap", "launcher.log")
}

func locate() (app, error) {
	exe, err := os.Executable()
	if err != nil {
		return app{}, err
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return app{}, err
	}
	base, err := dataHome()
	if err != nil {
		return app{}, err
	}
	a := app{resources: filepath.Dir(exe), support: filepath.Join(base, "MSNZap")}
	a.prefix = filepath.Join(a.support, "wine")
	return a, os.MkdirAll(a.support, 0700)
}

// requiredLibraries are the host libraries Messenger cannot work without,
// with the usual package on Debian/Ubuntu, Fedora and Arch.
var requiredLibraries = []struct{ soname, packages string }{
	{"libgnutls.so.30", "libgnutls30 / gnutls / gnutls"},
	{"libfreetype.so.6", "libfreetype6 / freetype / freetype2"},
	{"libfontconfig.so.1", "libfontconfig1 / fontconfig / fontconfig"},
	{"libX11.so.6", "libx11-6 / libX11 / libx11"},
	{"libXext.so.6", "libxext6 / libXext / libxext"},
	{"libXrender.so.1", "libxrender1 / libXrender / libxrender"},
}

// installedLibraries returns a lookup of host sonames; tests replace it.
var installedLibraries = hostLibraries

func (a app) preflight() error {
	has, err := installedLibraries()
	if err != nil {
		log.Printf("Warning: cannot check the host libraries (%v), continuing", err)
		return nil
	}
	var pt, en strings.Builder
	for _, lib := range requiredLibraries {
		if !has(lib.soname) {
			fmt.Fprintf(&pt, "\n  %s (pacote: %s)", lib.soname, lib.packages)
			fmt.Fprintf(&en, "\n  %s (package: %s)", lib.soname, lib.packages)
		}
	}
	if pt.Len() == 0 {
		return nil
	}
	return fmt.Errorf("O MSNZap precisa de bibliotecas que faltam neste sistema. Instale (Debian/Ubuntu / Fedora / Arch):%s\n\nMSNZap needs libraries that are missing on this system. Install (Debian/Ubuntu / Fedora / Arch):%s", pt.String(), en.String())
}

var ldconfigs = []string{"/sbin/ldconfig", "ldconfig"}

var libraryFolders = []string{"/lib", "/usr/lib", "/lib64", "/usr/lib64"}

func hostLibraries() (func(string) bool, error) {
	for _, ldconfig := range ldconfigs {
		// An empty list means there is no cache: try the next method.
		if out, err := exec.Command(ldconfig, "-p").Output(); err == nil {
			if set := parseLdconfig(string(out)); len(set) > 0 {
				return func(soname string) bool { return set[soname] }, nil
			}
		}
	}
	set, readable := map[string]bool{}, false
	for _, dir := range libraryFolders {
		for _, d := range []string{dir, filepath.Join(dir, "x86_64-linux-gnu")} {
			entries, err := os.ReadDir(d)
			if err != nil {
				continue
			}
			readable = true
			for _, e := range entries {
				set[e.Name()] = true
			}
		}
	}
	if !readable {
		return nil, errors.New("no ldconfig and no library folder found")
	}
	return func(soname string) bool { return set[soname] }, nil
}

// parseLdconfig reads `ldconfig -p`, keeping 64-bit entries only: Wine is 64-bit.
func parseLdconfig(out string) map[string]bool {
	set := map[string]bool{}
	for _, line := range strings.Split(out, "\n") {
		name, rest, ok := strings.Cut(strings.TrimSpace(line), " (")
		if ok && strings.Contains(rest, "x86-64") {
			set[name] = true
		}
	}
	return set
}

func (a app) platformEnv() []string { return nil }

func platformDLLOverrides() []string { return []string{"winemenubuilder.exe=d", "qcap=d"} }

const cancelLabel = "Cancelar / Cancel"

func (a app) setupNote(message string) *exec.Cmd {
	if path, err := exec.LookPath("zenity"); err == nil {
		return exec.Command(path, "--info", "--no-wrap", "--no-markup", "--title", "MSNZap", "--text", message, "--ok-label", cancelLabel)
	}
	if path, err := exec.LookPath("kdialog"); err == nil {
		return exec.Command(path, "--title", "MSNZap", "--msgbox", message, "--ok-label", cancelLabel)
	}
	return nil
}

// dialogCommand builds an error dialog with the first tool installed, or nil.
func dialogCommand(kind, message string) *exec.Cmd {
	if path, err := exec.LookPath("zenity"); err == nil {
		return exec.Command(path, "--"+kind, "--no-wrap", "--no-markup", "--title", "MSNZap", "--text", message)
	}
	if path, err := exec.LookPath("kdialog"); err == nil {
		return exec.Command(path, "--title", "MSNZap", "--"+kind, message)
	}
	if path, err := exec.LookPath("notify-send"); err == nil && kind == "error" {
		return exec.Command(path, "MSNZap", message)
	}
	return nil
}

func alert(message string) {
	log.Print("ALERT: ", strings.ReplaceAll(message, "\n", " "))
	if cmd := dialogCommand("error", message); cmd != nil {
		_ = cmd.Run()
	}
}

func (a app) messengerCommand(ctx context.Context) *exec.Cmd {
	cmd := a.wine(ctx, "msnmsgr.exe")
	cmd.Dir = filepath.Join(a.prefix, rankedDir)
	return cmd
}
