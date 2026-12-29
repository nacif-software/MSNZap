package main

import (
	"bytes"
	"errors"
	"log"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
)

func TestLocateUsesXDGDataHome(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("XDG_DATA_HOME", dir)
	a, err := locate()
	if err != nil {
		t.Fatal(err)
	}
	if a.support != filepath.Join(dir, "MSNZap") || a.prefix != filepath.Join(dir, "MSNZap", "wine") {
		t.Fatalf("support %q, prefix %q", a.support, a.prefix)
	}
	if want := filepath.Join(dir, "MSNZap", "launcher.log"); logHint() != want {
		t.Fatalf("logHint %q, want %q", logHint(), want)
	}
	exe, _ := os.Executable()
	if exe, _ = filepath.EvalSymlinks(exe); a.resources != filepath.Dir(exe) {
		t.Fatalf("resources %q", a.resources)
	}
}

func TestLocateFallsBackToLocalShare(t *testing.T) {
	home := t.TempDir()
	t.Setenv("XDG_DATA_HOME", "")
	t.Setenv("HOME", home)
	a, err := locate()
	if err != nil {
		t.Fatal(err)
	}
	if want := filepath.Join(home, ".local/share/MSNZap"); a.support != want || logHint() != filepath.Join(want, "launcher.log") {
		t.Fatalf("support %q, logHint %q", a.support, logHint())
	}
}

func TestLinuxWineEnvironment(t *testing.T) {
	a := app{prefix: t.TempDir(), support: t.TempDir(), resources: t.TempDir()}
	overrides := func(env []string) []string {
		var found []string
		for _, kv := range env {
			if strings.HasPrefix(kv, "MVK_") || strings.HasPrefix(kv, "GST_") {
				t.Errorf("Mac-only variable %q", kv)
			}
			if v, ok := strings.CutPrefix(kv, "WINEDLLOVERRIDES="); ok {
				found = append(found, v)
			}
		}
		return found
	}
	t.Setenv("WINEDLLOVERRIDES", "")
	os.Unsetenv("WINEDLLOVERRIDES")
	if got := overrides(a.messengerCommand(t.Context()).Env); !slices.Equal(got, []string{"winemenubuilder.exe=d;qcap=d"}) {
		t.Fatalf("runtime overrides %q", got)
	}
	if got := overrides(a.stepCommand(t.Context(), "wineboot").Env); !slices.Equal(got, []string{"winemenubuilder.exe=d;qcap=d;mscoree=;mshtml="}) {
		t.Fatalf("setup overrides %q", got)
	}
}

func TestMessengerCommandRunsMessengerDirectly(t *testing.T) {
	a := app{prefix: t.TempDir(), resources: t.TempDir()}
	cmd := a.messengerCommand(t.Context())
	if !strings.HasSuffix(cmd.Path, "wine/bin/wine") || !slices.Equal(cmd.Args[1:], []string{"msnmsgr.exe"}) || cmd.Dir != filepath.Join(a.prefix, rankedDir) {
		t.Fatalf("%v in %q", cmd.Args, cmd.Dir)
	}
}

func fakeTool(t *testing.T, dir, name string) {
	t.Helper()
	if err := os.WriteFile(filepath.Join(dir, name), []byte("#!/bin/sh\n"), 0700); err != nil {
		t.Fatal(err)
	}
}

func TestDialogFallbackOrder(t *testing.T) {
	a := app{}
	t.Setenv("PATH", t.TempDir())
	if a.setupNote("hello") != nil {
		t.Fatal("setupNote without a dialog tool should be nil")
	}
	if dialogCommand("error", "x") != nil {
		t.Fatal("no tool, no command")
	}

	dir := t.TempDir()
	fakeTool(t, dir, "notify-send")
	t.Setenv("PATH", dir)
	if a.setupNote("hello") != nil {
		t.Fatal("notify-send is for errors only")
	}
	if cmd := dialogCommand("error", "x"); cmd == nil || filepath.Base(cmd.Path) != "notify-send" {
		t.Fatalf("errors should fall back to notify-send, got %v", cmd)
	}

	fakeTool(t, dir, "kdialog")
	cmd := a.setupNote("hello")
	if cmd == nil || filepath.Base(cmd.Path) != "kdialog" || !slices.Contains(cmd.Args, "Cancelar / Cancel") || !slices.Contains(cmd.Args, "hello") {
		t.Fatalf("want kdialog with the cancel label, got %v", cmd)
	}

	fakeTool(t, dir, "zenity")
	cmd = a.setupNote("hello")
	if cmd == nil || filepath.Base(cmd.Path) != "zenity" || !slices.Contains(cmd.Args, "--no-wrap") || !slices.Contains(cmd.Args, "--no-markup") || !slices.Contains(cmd.Args, "Cancelar / Cancel") {
		t.Fatalf("want zenity with the cancel label, got %v", cmd)
	}
}

func withLookup(t *testing.T, f func() (func(string) bool, error)) {
	t.Helper()
	old := installedLibraries
	t.Cleanup(func() { installedLibraries = old })
	installedLibraries = f
}

func TestPreflightNamesMissingLibrary(t *testing.T) {
	withLookup(t, func() (func(string) bool, error) {
		return func(soname string) bool { return soname != "libgnutls.so.30" }, nil
	})
	err := app{}.preflight()
	if err == nil || !strings.Contains(err.Error(), "libgnutls.so.30") || !strings.Contains(err.Error(), "libgnutls30") {
		t.Fatalf("got %v", err)
	}
	if strings.Contains(err.Error(), "libfreetype") {
		t.Fatalf("names a library that is present: %v", err)
	}

	withLookup(t, func() (func(string) bool, error) { return func(string) bool { return true }, nil })
	if err := (app{}).preflight(); err != nil {
		t.Fatal(err)
	}
}

func TestPreflightWithoutLookup(t *testing.T) {
	withLookup(t, func() (func(string) bool, error) { return nil, errors.New("no ldconfig") })
	var out bytes.Buffer
	log.SetOutput(&out)
	defer log.SetOutput(os.Stderr)
	if err := (app{}).preflight(); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(out.String(), "no ldconfig") {
		t.Fatalf("no warning logged: %q", out.String())
	}
}

func TestParseLdconfig(t *testing.T) {
	out := "2 libs found in cache\n\tlibX11.so.6 (libc6,x86-64) => /usr/lib/libX11.so.6\n\tlibXext.so.6 (libc6) => /usr/lib32/libXext.so.6\n"
	got := parseLdconfig(out)
	if !got["libX11.so.6"] || got["libXext.so.6"] {
		t.Fatalf("%v", got)
	}
}

func TestEmptyLdconfigFallsBackToScan(t *testing.T) {
	dir := t.TempDir()
	fakeTool(t, dir, "ldconfig")
	lib := t.TempDir()
	if err := os.WriteFile(filepath.Join(lib, "libX11.so.6"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	oldL, oldF := ldconfigs, libraryFolders
	defer func() { ldconfigs, libraryFolders = oldL, oldF }()
	ldconfigs, libraryFolders = []string{filepath.Join(dir, "ldconfig")}, []string{lib}
	has, err := hostLibraries()
	if err != nil || !has("libX11.so.6") || has("libXext.so.6") {
		t.Fatalf("err %v", err)
	}
}
