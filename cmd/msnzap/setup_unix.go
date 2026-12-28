//go:build darwin || linux

package main

import (
	"archive/zip"
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

// Pinned downloads, the same as in installer/Installer-Helper.ps1, which records
// where they come from. MSNZap ships no Microsoft or Escargot files.
type download struct{ url, sum, member, memberSum string }

var (
	messengerZip = download{
		"https://storage.levelleap.com/nina/clients/msnp/patched-installer/msn/escargot-wlm-14.0.8117.0416-en.zip",
		"4606cde0e20fad5a382eea6441740332796d37830f76bbdbf948be9fb47ab08e",
		"escargot-wlm-14.0.8117.0416-en.exe",
		"e0d0450780af50ccf46408dd46321a9d611e700d3b9258fbaba0ff995aeb7b75"}
	databaseZip = download{
		"https://static.nina.chat/distro/EscargotWin24H2.zip",
		"125213062071f17aed267cde94ecfb3193ca21cacec2c82f257c0cfde1f17ae8",
		"EscargotWin11Patcher.exe",
		"07679968f6148adc3f4f2208c139793b9773a55e52129d3df9ac7dba55643729"}
	// The contact database engine, read as data from the second download.
	databaseFiles = []struct {
		name         string
		offset, size int
		sum          string
	}{
		{"esent.dll", 20302581, 1699328, "6a4d96ac83989d47d80332e41e627f2607a3b2167e1a5d8e21361136c4424633"},
		{"esentprf.dll", 22001909, 38912, "fbdd3bb4bf8f6854aa4e7e6ad4f86ea3e62363c86d87d2de884dc343a58c7d07"},
	}
	installed = map[string]string{
		messengerDir + "/msnmsgr.exe":    "59867c3cd9b1a8a4d241b2584a0f4b532be44100b6ac55ae28b7310c4695d0f9",
		messengerDir + "/uxcontacts.dll": "9379a15ccca83af41fbf6ca1cb409ef62063b053c4b38e750e971621549435eb",
		contactsDir + "/wlcomm.exe":      "48e25add64a01e4973b6b50699deac6b8a0696bf2b5a730911fdb1d5adb03a70",
	}
	switcher = []string{ // escargot.dll as shipped in the package and by Switcher
		"a7d7a5104fa82a831a4b9efc9c84c5220772ce64a5614bc48e91a9c5cecd5cfe",
		"9dd4e0866a6bc850bd8c78e44cf8d7025727d3cf9155a3ea0d32ba27bddd3f2e"}
)

const routing = "[options]\r\ntype=msn\r\nserver=127.0.0.1\r\nconfigserver=127.0.0.1\r\n[debug]\r\nenable=0\r\nhooks=0\r\n"

func (a app) ready() bool {
	_, err := os.Stat(filepath.Join(a.prefix, rankedDir, "msnmsgr.exe"))
	return err == nil
}

// setup builds the Wine folder on the side and puts it in place once complete, so
// that an interrupted setup simply starts over and never leaves half a Messenger.
func (a app) setup(ctx context.Context) (err error) {
	if _, err := os.Stat(a.prefix); err == nil {
		return fmt.Errorf("%s exists but has no Messenger. Move it away and open MSNZap again", a.prefix)
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	stop, err := watchNote(a.setupNote("Preparando o MSNZap pela primeira vez. Isso leva alguns minutos e baixa 50 MB. O Messenger abre sozinho no final.\n\n"+
		"Setting up MSNZap for the first time. This takes a few minutes and downloads 50 MB. Messenger opens by itself when it is ready."), cancel)
	if err != nil {
		return err
	}
	defer func() {
		stop()
		if errors.Is(ctx.Err(), context.Canceled) && err != nil {
			err = context.Canceled
		}
	}()

	final := a.prefix
	a.prefix = filepath.Join(a.support, "wine.partial")
	a.stopWine() // left over from a setup that was killed
	if err := os.RemoveAll(a.prefix); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			a.stopWine()
			_ = os.RemoveAll(a.prefix)
		}
	}()
	temp, err := os.MkdirTemp("", "msnzap-setup-")
	if err != nil {
		return err
	}
	defer os.RemoveAll(temp)

	type result struct {
		data []byte
		err  error
	}
	database := make(chan result, 1)
	go func() { data, err := databaseZip.fetch(ctx); database <- result{data, err} }()
	messenger, err := messengerZip.fetch(ctx)
	if err != nil {
		return err
	}
	installer := filepath.Join(temp, messengerZip.member)
	if err := os.WriteFile(installer, messenger, 0600); err != nil {
		return err
	}
	engine := <-database
	if engine.err != nil {
		return engine.err
	}

	log.Print("Creating the Wine folder")
	if err := os.MkdirAll(a.prefix, 0700); err != nil {
		return err
	}
	if err := a.settings(ctx); err != nil {
		return err
	}
	log.Print("Installing Messenger")
	if err := a.step(ctx, installer, "/S"); err != nil {
		return err
	}
	if err := a.finish(engine.data); err != nil {
		return err
	}
	if err := a.setStamp(); err != nil {
		return err
	}
	a.stopWine()
	return os.Rename(a.prefix, final)
}

// watchNote runs the setup dialog and calls cancel when the user answers it. The
// returned stop closes the dialog. A nil note does nothing.
func watchNote(note *exec.Cmd, cancel func()) (stop func(), err error) {
	if note == nil {
		return func() {}, nil
	}
	if err := note.Start(); err != nil {
		return nil, err
	}
	closed := make(chan struct{})
	go func() {
		defer close(closed)
		if note.Wait() == nil { // the button; a failed or ended dialog changes nothing
			log.Print("Setup cancelled")
			cancel()
		}
	}()
	return func() {
		_ = note.Process.Kill()
		<-closed
	}, nil
}

// stepCommand prepares one Windows program of the setup.
func (a app) stepCommand(ctx context.Context, args ...string) *exec.Cmd {
	cmd := a.wine(ctx, args...)
	cmd.Dir = a.support
	cmd.Env = a.env("mscoree=", "mshtml=") // no offers to install Mono and Gecko
	return cmd
}

// step runs one Windows program of the setup and waits for everything it started.
func (a app) step(ctx context.Context, args ...string) error {
	if err := a.stepCommand(ctx, args...).Run(); err != nil {
		return fmt.Errorf("%s: %w", filepath.Base(args[0]), err)
	}
	return a.tool(ctx, "wineserver", "-w").Run()
}

// settings creates or updates the Windows side of the Wine folder.
func (a app) settings(ctx context.Context) error {
	// -r skips the programs that run at logon: Messenger registers itself there.
	if err := a.step(ctx, "wineboot", "-r", "-u"); err != nil {
		return err
	}
	if err := copyFile(a.path("windows/msnzapband.dll"), filepath.Join(a.prefix, "drive_c/windows/syswow64/msnzapband.dll")); err != nil {
		return err
	}
	return a.step(ctx, "regedit", "/S", winePath(a.path("windows/msnzap.reg")))
}

// rankedVersion must change together with ranked, so that updates apply it again.
const rankedVersion = "1"

func (a app) stampFile() string { return filepath.Join(a.prefix, ".msnzap-setup") }

// stamp identifies what this version of the app puts into the Wine folder.
func (a app) stamp() (string, error) {
	all := []byte(rankedVersion)
	for _, name := range []string{"windows/msnzapband.dll", "windows/msnzap.reg", "wine/share/wine/wine.inf"} {
		data, err := os.ReadFile(a.path(name))
		if err != nil {
			return "", err
		}
		all = append(all, hash(data)...)
	}
	return hash(all), nil
}

func (a app) setStamp() error {
	stamp, err := a.stamp()
	if err != nil {
		return err
	}
	return os.WriteFile(a.stampFile(), []byte(stamp), 0600)
}

// update brings a Wine folder made by another version of the app up to date.
func (a app) update(ctx context.Context) error {
	stamp, err := a.stamp()
	if err != nil {
		return err
	}
	if old, err := os.ReadFile(a.stampFile()); err == nil && string(old) == stamp {
		return nil
	}
	log.Print("Updating the Wine folder")
	content, err := a.original()
	if err != nil {
		return err
	}
	if err := a.settings(ctx); err != nil {
		return err
	}
	if err := a.ranked(content); err != nil {
		return err
	}
	return a.setStamp()
}

// finish verifies the installed Messenger, adds the contact database engine and
// the routing files, and makes the copy that MSNZap starts.
func (a app) finish(engine []byte) error {
	file := func(name string) string { return filepath.Join(a.prefix, name) }
	content, err := a.original()
	if err != nil {
		return err
	}
	for _, dir := range []string{messengerDir, contactsDir} {
		data, err := os.ReadFile(file(dir + "/escargot.dll"))
		if err != nil {
			return err
		}
		if !slices.Contains(switcher, hash(data)) {
			return errors.New("unexpected version of escargot.dll")
		}
	}
	for _, f := range databaseFiles {
		if len(engine) < f.offset+f.size || hash(engine[f.offset:f.offset+f.size]) != f.sum {
			return fmt.Errorf("unexpected content for %s", f.name)
		}
		if err := os.WriteFile(file(contactsDir+"/"+f.name), engine[f.offset:f.offset+f.size], 0600); err != nil {
			return err
		}
	}
	for _, name := range []string{messengerDir + "/msnmsgr.exe", contactsDir + "/wlcomm.exe"} {
		if err := os.WriteFile(file(name+"-escargot.ini"), []byte(routing), 0600); err != nil {
			return err
		}
	}
	return a.ranked(content)
}

// original reads the installed Messenger files, which must be the known version.
func (a app) original() (map[string][]byte, error) {
	content := map[string][]byte{}
	for name, sum := range installed {
		data, err := os.ReadFile(filepath.Join(a.prefix, name))
		if err != nil {
			return nil, err
		}
		if hash(data) != sum {
			return nil, fmt.Errorf("unexpected version of %s", filepath.Base(name))
		}
		content[name] = data
	}
	return content, nil
}

func (a app) ranked(content map[string][]byte) error {
	return ranked(filepath.Join(a.prefix, messengerDir), filepath.Join(a.prefix, rankedDir),
		content[messengerDir+"/msnmsgr.exe"], content[messengerDir+"/uxcontacts.dll"])
}

// ranked makes the copy of Messenger with newest-first contacts and conversation
// titles without the local address. Get-RankedMessenger in
// windows/Start-WhatsMSN.ps1 makes the same changes and explains them. The Busy
// change is only for Wine.
func ranked(source, target string, messenger, contacts []byte) error {
	contacts, messenger = bytes.Clone(contacts), bytes.Clone(messenger)
	contacts[0x20C64], contacts[0x20C65] = 0x8E, 0x0C
	contacts[0x39955], contacts[0x39956] = 0x35, 0x67
	messenger[0x1BF812] = 0xEB
	// Messenger starts as Busy, which mutes it, when it finds no taskbar that stays
	// on top: on Windows that means a full-screen app. Wine has no such taskbar.
	// Clear the initial flag at RVA 1AFA53 (INC AL -> XOR AL,AL).
	messenger[0x1AEE53] = 0x30
	if err := os.MkdirAll(target, 0700); err != nil {
		return err
	}
	files, err := os.ReadDir(source)
	if err != nil {
		return err
	}
	for _, f := range files {
		wanted := f.Name() == "msnmsgr.exe-escargot.ini" ||
			slices.Contains([]string{".dll", ".mct", ".thm", ".wma", ".xml"}, strings.ToLower(filepath.Ext(f.Name())))
		if f.Type().IsRegular() && wanted && f.Name() != "uxcontacts.dll" {
			if err := copyFile(filepath.Join(source, f.Name()), filepath.Join(target, f.Name())); err != nil {
				return err
			}
		}
	}
	return errors.Join(os.WriteFile(filepath.Join(target, "uxcontacts.dll"), contacts, 0600),
		os.WriteFile(filepath.Join(target, "msnmsgr.exe"), messenger, 0600))
}

// fetch downloads the ZIP, trying again when the slow servers drop the
// connection, and returns the one verified file in it.
func (d download) fetch(ctx context.Context) ([]byte, error) {
	var data []byte
	var err error
	for try := 1; try <= 5; try++ {
		log.Printf("Downloading %s", d.url)
		if data, err = get(ctx, d.url); err == nil {
			break
		}
		log.Printf("Attempt %d: %v", try, err)
		select {
		case <-ctx.Done():
			return nil, ctx.Err()
		case <-time.After(3 * time.Second):
		}
	}
	if err != nil {
		return nil, fmt.Errorf("O download do Messenger falhou. Verifique a internet. / Could not download Messenger. Check your connection.\n\n%w", err)
	}
	return d.open(data)
}

func (d download) open(data []byte) ([]byte, error) {
	if hash(data) != d.sum {
		return nil, fmt.Errorf("the download of %s is not the expected file and was not used", d.member)
	}
	archive, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, err
	}
	f, err := archive.Open(d.member)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	content, err := io.ReadAll(f)
	if err == nil && hash(content) != d.memberSum {
		err = fmt.Errorf("%s is not the expected file and was not used", d.member)
	}
	return content, err
}

func get(ctx context.Context, url string) ([]byte, error) {
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	request.Header.Set("User-Agent", "MSNZap-Setup")
	response, err := http.DefaultClient.Do(request)
	if err != nil {
		return nil, err
	}
	defer response.Body.Close()
	if response.StatusCode != http.StatusOK {
		return nil, errors.New(response.Status)
	}
	return io.ReadAll(io.LimitReader(response.Body, 64<<20))
}

func hash(data []byte) string { return fmt.Sprintf("%x", sha256.Sum256(data)) }

func copyFile(from, to string) error {
	data, err := os.ReadFile(from)
	if err != nil {
		return err
	}
	return os.WriteFile(to, data, 0600)
}
