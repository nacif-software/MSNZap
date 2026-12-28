//go:build darwin || linux

package main

import (
	"archive/zip"
	"bufio"
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"io"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestProxyReachesOnlyTheBridge(t *testing.T) {
	server, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer server.Close()
	go http.Serve(server, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, _ := io.ReadAll(r.Body)
		io.WriteString(w, r.Host+r.URL.Path+" "+string(body))
	}))
	old := proxyRoutes
	defer func() { proxyRoutes = old }()
	proxyRoutes = map[string]string{"127.0.0.1:80": server.Addr().String(), "127.0.0.1:443": server.Addr().String()}

	ask := func(request string) (int, string) {
		client, inside := net.Pipe()
		defer client.Close()
		go proxy(inside)
		go io.WriteString(client, request)
		in := bufio.NewReader(client)
		response, err := http.ReadResponse(in, nil)
		if err != nil {
			t.Fatal(err)
		}
		if strings.HasPrefix(request, "CONNECT") && response.StatusCode == 200 {
			go io.WriteString(client, "GET /tunnel HTTP/1.1\r\nHost: inside\r\nConnection: close\r\n\r\n")
			if response, err = http.ReadResponse(in, nil); err != nil {
				t.Fatal(err)
			}
		}
		body, _ := io.ReadAll(response.Body)
		return response.StatusCode, string(body)
	}
	for _, test := range []struct {
		request string
		status  int
		body    string
	}{
		{"POST http://127.0.0.1/config HTTP/1.1\r\nHost: 127.0.0.1\r\nContent-Length: 2\r\n\r\nhi", 200, "127.0.0.1/config hi"},
		{"CONNECT 127.0.0.1:443 HTTP/1.1\r\nHost: 127.0.0.1:443\r\n\r\n", 200, "inside/tunnel "},
		{"GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n", 403, ""},
		{"CONNECT 127.0.0.1:22 HTTP/1.1\r\nHost: 127.0.0.1:22\r\n\r\n", 403, ""},
	} {
		if status, body := ask(test.request); status != test.status || body != test.body {
			t.Errorf("%q: got %d %q", strings.SplitN(test.request, "\r", 2)[0], status, body)
		}
	}
}

func TestDownloadIsVerified(t *testing.T) {
	var file bytes.Buffer
	archive := zip.NewWriter(&file)
	w, _ := archive.Create("setup.exe")
	io.WriteString(w, "content")
	archive.Close()
	good := download{sum: hash(file.Bytes()), member: "setup.exe", memberSum: hash([]byte("content"))}
	if data, err := good.open(file.Bytes()); err != nil || string(data) != "content" {
		t.Fatalf("%q %v", data, err)
	}
	wrongZip, wrongMember := good, good
	wrongZip.sum, wrongMember.memberSum = hash(nil), hash(nil)
	for _, d := range []download{wrongZip, wrongMember} {
		if _, err := d.open(file.Bytes()); err == nil {
			t.Error("accepted an unexpected file")
		}
	}
}

func TestUsableCertificate(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, days int) (string, string) {
		k, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			t.Fatal(err)
		}
		leaf := x509.Certificate{SerialNumber: big.NewInt(1), NotAfter: time.Now().AddDate(0, 0, days)}
		der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, &k.PublicKey, k)
		if err != nil {
			t.Fatal(err)
		}
		cert, key := filepath.Join(dir, name+"-cert.pem"), filepath.Join(dir, name+"-key.pem")
		if err := errors.Join(os.WriteFile(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0600),
			os.WriteFile(key, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}), 0600)); err != nil {
			t.Fatal(err)
		}
		return cert, key
	}
	cert, key := write("good", 100)
	expiring, expiringKey := write("expiring", 5)
	missing := filepath.Join(dir, "missing.pem")
	for _, test := range []struct {
		cert, key string
		want      bool
	}{{cert, key, true}, {missing, key, false}, {cert, missing, false}, {cert, expiringKey, false}, {expiring, expiringKey, false}} {
		if got := usable(test.cert, test.key); got != test.want {
			t.Errorf("%s with %s: %v", filepath.Base(test.cert), filepath.Base(test.key), got)
		}
	}
}

func TestLauncherState(t *testing.T) {
	lock, err := os.Create(filepath.Join(t.TempDir(), "lock"))
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	for _, state := range []string{stateStarting, stateOpen, stateClosing} {
		setState(lock, state)
		if got := readState(lock); got != state {
			t.Errorf("got %q, want %q", got, state)
		}
	}
}

func TestRankedCopyLeavesTheInstallationAlone(t *testing.T) {
	source, target := t.TempDir(), filepath.Join(t.TempDir(), "ranked")
	messenger, contacts := make([]byte, 0x1C0000), make([]byte, 0x40000)
	for name, data := range map[string][]byte{"msnmsgr.exe": messenger, "uxcontacts.dll": contacts,
		"other.DLL": {1}, "msvs.exe": {2}, "msnmsgr.exe-escargot.ini": []byte(routing)} {
		if err := os.WriteFile(filepath.Join(source, name), data, 0600); err != nil {
			t.Fatal(err)
		}
	}
	if err := ranked(source, target, messenger, contacts); err != nil {
		t.Fatal(err)
	}
	for name, change := range map[string]map[int]byte{
		"msnmsgr.exe":    {0x1BF812: 0xEB, 0x1AEE53: 0x30},
		"uxcontacts.dll": {0x20C64: 0x8E, 0x20C65: 0x0C, 0x39955: 0x35, 0x39956: 0x67},
	} {
		before, _ := os.ReadFile(filepath.Join(source, name))
		after, err := os.ReadFile(filepath.Join(target, name))
		if err != nil || len(after) != len(before) {
			t.Fatalf("%s: %d bytes, %v", name, len(after), err)
		}
		for i := range after {
			if after[i] != change[i] || before[i] != 0 {
				t.Fatalf("%s: unexpected byte at %#x", name, i)
			}
		}
	}
	for name, want := range map[string]bool{"other.DLL": true, "msnmsgr.exe-escargot.ini": true, "msvs.exe": false} {
		if _, err := os.Stat(filepath.Join(target, name)); (err == nil) != want {
			t.Errorf("%s copied: %v, want %v", name, !want, want)
		}
	}
}

func TestStepCommandKeepsPlatformOverrides(t *testing.T) {
	t.Setenv("WINEDLLOVERRIDES", "") // restored on cleanup
	os.Unsetenv("WINEDLLOVERRIDES")
	old := dllOverrides
	defer func() { dllOverrides = old }()
	dllOverrides = func() []string { return []string{"x=d"} }

	cmd := app{prefix: t.TempDir(), support: t.TempDir()}.stepCommand(t.Context(), "wineboot")
	var got []string
	for _, entry := range cmd.Env {
		if value, ok := strings.CutPrefix(entry, "WINEDLLOVERRIDES="); ok {
			got = append(got, value)
		}
	}
	if len(got) != 1 || got[0] != "x=d;mscoree=;mshtml=" {
		t.Errorf("WINEDLLOVERRIDES entries: %q", got)
	}
}

func TestWatchNote(t *testing.T) {
	var cancelled atomic.Bool
	cancel := func() { cancelled.Store(true) }

	stop, err := watchNote(nil, cancel)
	if err != nil {
		t.Fatal(err)
	}
	stop()
	if cancelled.Load() {
		t.Error("a missing note cancelled the setup")
	}

	called := make(chan struct{})
	answered := exec.Command("true")
	stop, err = watchNote(answered, func() { cancel(); close(called) })
	if err != nil {
		t.Fatal(err)
	}
	select {
	case <-called:
	case <-time.After(5 * time.Second):
		t.Fatal("an answered note did not cancel the setup")
	}
	stop()
	if !cancelled.Load() {
		t.Error("an answered note did not cancel the setup")
	}

	cancelled.Store(false)
	open := exec.Command("sleep", "30")
	if stop, err = watchNote(open, cancel); err != nil {
		t.Fatal(err)
	}
	stop()
	if cancelled.Load() {
		t.Error("closing the note cancelled the setup")
	}
}

func TestProxyLogsRefusedHosts(t *testing.T) {
	var logs bytes.Buffer
	log.SetOutput(&logs)
	defer log.SetOutput(os.Stderr)

	client, inside := net.Pipe()
	defer client.Close()
	go proxy(inside)
	go io.WriteString(client, "GET http://example.com/ HTTP/1.1\r\nHost: example.com\r\n\r\n")
	response, err := http.ReadResponse(bufio.NewReader(client), nil)
	if err != nil {
		t.Fatal(err)
	}
	if response.StatusCode != 403 {
		t.Errorf("status %d", response.StatusCode)
	}
	if !strings.Contains(logs.String(), "proxy: refused example.com:80") {
		t.Errorf("log: %q", logs.String())
	}
}
