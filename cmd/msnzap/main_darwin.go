// The macOS app: Windows Live Messenger 2009 on a private copy of Wine, next to
// the native bridge. It does the work of the Windows installer and of
// Start-WhatsMSN.ps1. Everything it writes is in
// ~/Library/Application Support/MSNZap; the app itself is never changed.
package main

import (
	"context"
	"crypto/sha256"
	"crypto/tls"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"
)

const (
	messengerDir = "drive_c/Program Files (x86)/Windows Live/Messenger"
	contactsDir  = "drive_c/Program Files (x86)/Windows Live/Contacts"
	rankedDir    = "drive_c/MSNZap/Messenger"
	webAddr      = "127.0.0.1:18443"
	httpAddr     = "127.0.0.1:18080"
	msnpAddr     = "127.0.0.1:1863"
)

type app struct {
	resources string // MSNZap.app/Contents/Resources
	support   string // ~/Library/Application Support/MSNZap
	prefix    string // the Wine folder in use
}

func (a app) path(name string) string { return filepath.Join(a.resources, name) }
func (a app) data() string            { return filepath.Join(a.support, "data") }

// wine prepares a command that runs a Windows program in the private Wine folder.
func (a app) wine(ctx context.Context, args ...string) *exec.Cmd {
	return a.tool(ctx, "wine", args...)
}

func (a app) tool(ctx context.Context, name string, args ...string) *exec.Cmd {
	cmd := exec.CommandContext(ctx, a.path("wine/bin/"+name), args...)
	cmd.Env = a.env()
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd
}

func (a app) env() []string {
	return append(os.Environ(),
		"WINEPREFIX="+a.prefix,
		"WINEDEBUG=-all",
		"MVK_CONFIG_LOG_LEVEL=0",
		"GST_PLUGIN_SYSTEM_PATH_1_0="+a.path("gstreamer"),
		"GST_REGISTRY_1_0="+filepath.Join(a.support, "gstreamer-registry.bin"))
}

// stopWine ends every program in the Wine folder and waits until it is saved.
func (a app) stopWine() {
	ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
	defer cancel()
	_ = a.tool(ctx, "wineserver", "-k").Run() // fails when nothing is running
	_ = a.tool(ctx, "wineserver", "-w").Run()
}

// winePath names a Mac file the way Windows programs in Wine see it.
func winePath(path string) string { return "Z:" + strings.ReplaceAll(path, "/", `\`) }

func main() {
	a, err := locate()
	if err == nil {
		switch {
		case os.Getenv("MSNZAP_TILE_FILE") != "": // called by the bridge
			// Becomes the helper, so that the bridge's time limit reaches it.
			cmd := a.wine(context.Background(), a.path("windows/setpicture.exe"),
				os.Getenv("MSNZAP_TILE_ACCOUNT"), winePath(os.Getenv("MSNZAP_TILE_FILE")))
			log.Print(syscall.Exec(cmd.Path, cmd.Args, cmd.Environ()))
			os.Exit(1)
		case len(os.Args) == 2 && os.Args[1] == "-run":
			err = a.run()
		default:
			err = a.detach()
		}
	}
	if err != nil && !errors.Is(err, context.Canceled) {
		log.Print(err)
		alert(err.Error() + "\n\nLog: ~/Library/Application Support/MSNZap/launcher.log")
		os.Exit(1)
	}
}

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

// detach continues in the background, so that opening the app again starts a new
// launcher, which brings Messenger back, instead of waking up this one.
func (a app) detach() error {
	if exec.Command("/usr/bin/arch", "-x86_64", "/usr/bin/true").Run() != nil {
		return errors.New("O MSNZap precisa do Rosetta. Abra o Terminal e execute: softwareupdate --install-rosetta\n\nMSNZap needs Rosetta. Open Terminal and run: softwareupdate --install-rosetta")
	}
	name := filepath.Join(a.support, "launcher.log")
	if info, err := os.Stat(name); err == nil && info.Size() > 1<<20 {
		_ = os.Rename(name, name+".old")
	}
	out, err := os.OpenFile(name, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	defer out.Close()
	exe, err := os.Executable()
	if err != nil {
		return err
	}
	cmd := exec.Command(exe, "-run")
	cmd.Dir, cmd.Stdout, cmd.Stderr = a.support, out, out
	cmd.SysProcAttr = &syscall.SysProcAttr{Setsid: true}
	return cmd.Start()
}

func (a app) run() (err error) {
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM, syscall.SIGHUP)
	defer cancel()
	defer func() {
		if ctx.Err() != nil { // asked to quit: whatever that interrupted is not an error
			err = nil
		}
	}()
	lock, err := os.OpenFile(filepath.Join(a.support, "launcher.lock"), os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	defer lock.Close()
	for syscall.Flock(int(lock.Fd()), syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		switch readState(lock) {
		case stateOpen:
			// A second Messenger shows the first one's window and exits with an error.
			_ = a.messenger(ctx).Run()
			if readState(lock) != stateClosing || ctx.Err() != nil {
				return nil
			}
			// The first one was just being closed and took this one along: start again.
		case stateClosing: // wait for it, then start again
			select {
			case <-time.After(200 * time.Millisecond):
			case <-ctx.Done():
				return nil
			}
		default: // the window is on its way
			return nil
		}
	}
	setState(lock, stateStarting)
	log.Print("MSNZap starting")
	if !a.ready() {
		if err := a.setup(ctx); err != nil {
			return fmt.Errorf("Nao foi possivel preparar o Messenger. / Could not set up Messenger.\n\n%w", err)
		}
	}
	a.stopWine() // left over from a launcher that was killed
	if err := a.update(ctx); err != nil {
		a.stopWine()
		return fmt.Errorf("Nao foi possivel atualizar o Messenger. / Could not update Messenger.\n\n%w", err)
	}
	proxy, err := listenProxy()
	if err != nil {
		return busy(err)
	}
	defer proxy.Close()
	bridge, err := a.startBridge(ctx)
	if err != nil {
		return err
	}
	defer bridge.stop()
	defer a.stopWine()
	if err := a.trustCertificate(ctx); err != nil {
		return err
	}

	exited := make(chan error, 1)
	go func() {
		for try := 0; ; try++ {
			start := time.Now()
			// Any earlier, a second Messenger could take the place of this one.
			open := time.AfterFunc(8*time.Second, func() { setState(lock, stateOpen) })
			err := a.messenger(ctx).Run()
			open.Stop()
			// Messenger under Wine rarely crashes while it starts. Try once more.
			if err != nil && ctx.Err() == nil && try == 0 && time.Since(start) < 30*time.Second {
				log.Printf("Messenger stopped while starting (%v), trying again", err)
				continue
			}
			exited <- err
			return
		}
	}()
	defer setState(lock, stateClosing) // runs before Wine and the bridge are stopped
	select {
	case err := <-exited:
		log.Printf("Messenger closed (%v)", err)
		return nil
	case err := <-bridge.done:
		bridge.done <- err // for stop
		return fmt.Errorf("A ponte do MSNZap parou. / The MSNZap bridge stopped (%v).", err)
	case <-ctx.Done():
		return nil
	}
}

// The lock file also tells a second launcher what the running one is doing.
const (
	stateStarting = "starting"
	stateOpen     = "open"
	stateClosing  = "closing"
)

func setState(lock *os.File, state string) {
	_ = lock.Truncate(0)
	_, _ = lock.WriteAt([]byte(state), 0)
}

func readState(lock *os.File) string {
	data, _ := io.ReadAll(io.NewSectionReader(lock, 0, 16))
	return string(data)
}

func (a app) messenger(ctx context.Context) *exec.Cmd {
	cmd := a.wine(ctx, "msnmsgr.exe")
	cmd.Dir = filepath.Join(a.prefix, rankedDir)
	return cmd
}

func busy(err error) error {
	return fmt.Errorf("Outro programa esta usando uma porta de que o MSNZap precisa (1863, 18080, 18443 ou 18888). Feche-o e tente de novo.\n\nAnother program is using a port that MSNZap needs (1863, 18080, 18443 or 18888). Close it and try again.\n\n%w", err)
}

type process struct {
	cmd   *exec.Cmd
	stdin io.Closer
	done  chan error
}

func (p process) stop() {
	p.stdin.Close() // the bridge exits on end of input
	select {
	case <-p.done:
	case <-time.After(10 * time.Second):
		_ = p.cmd.Process.Kill()
	}
}

func (a app) startBridge(ctx context.Context) (process, error) {
	for _, addr := range []string{msnpAddr, webAddr, httpAddr} {
		l, err := net.Listen("tcp4", addr)
		if err != nil {
			return process{}, busy(err)
		}
		l.Close()
	}
	exe := a.path("whatsmsn")
	if err := a.certificate(exe); err != nil {
		return process{}, err
	}
	self, err := os.Executable()
	if err != nil {
		return process{}, err
	}
	// It would read Messenger's process id from stdin, which means nothing on the
	// Mac. It never gets one: the open pipe alone ties the bridge to this process.
	cmd := exec.Command(exe, "-data", a.data(), "-web", webAddr, "-http", httpAddr, "-follow-messenger")
	cmd.Env = append(os.Environ(), "MSNZAP_PICTURE_HELPER="+self)
	cmd.Stderr = os.Stderr // stdout holds the private pairing address
	stdin, err := cmd.StdinPipe()
	if err != nil {
		return process{}, err
	}
	if err := cmd.Start(); err != nil {
		return process{}, err
	}
	p := process{cmd, stdin, make(chan error, 1)}
	go func() { p.done <- cmd.Wait() }()
	for _, addr := range []string{msnpAddr, webAddr, httpAddr} {
		for until := time.Now().Add(30 * time.Second); ; time.Sleep(100 * time.Millisecond) {
			if c, err := net.DialTimeout("tcp4", addr, time.Second); err == nil {
				c.Close()
				break
			}
			select {
			case err := <-p.done:
				p.done <- err
				return p, fmt.Errorf("A ponte do MSNZap fechou ao iniciar. / The MSNZap bridge closed while starting (%v).", err)
			case <-ctx.Done():
				p.stop()
				return p, ctx.Err()
			default:
			}
			if time.Now().After(until) {
				p.stop()
				return p, errors.New("A ponte do MSNZap nao respondeu. / The MSNZap bridge did not answer.")
			}
		}
	}
	return p, nil
}

// certificate creates the bridge's local certificate, and a new one when it is
// about to expire or was left incomplete. Only the private Wine folder trusts it, so no one has to ask.
func (a app) certificate(bridge string) error {
	cert, key := filepath.Join(a.data(), "loopback-cert.pem"), filepath.Join(a.data(), "loopback-key.pem")
	if !usable(cert, key) {
		log.Print("Creating the local certificate")
		for _, name := range []string{cert, key} {
			if err := os.Remove(name); err != nil && !errors.Is(err, os.ErrNotExist) {
				return err
			}
		}
	}
	cmd := exec.Command(bridge, "-init-tls", "-data", a.data())
	cmd.Stdout, cmd.Stderr = os.Stdout, os.Stderr
	return cmd.Run() // keeps an existing certificate
}

func usable(cert, key string) bool {
	pair, err := tls.LoadX509KeyPair(cert, key)
	return err == nil && time.Until(pair.Leaf.NotAfter) > 14*24*time.Hour
}

func (a app) trustCertificate(ctx context.Context) error {
	cert := filepath.Join(a.data(), "loopback-cert.pem")
	data, err := os.ReadFile(cert)
	if err != nil {
		return err
	}
	marker, sum := filepath.Join(a.prefix, ".msnzap-certificate"), fmt.Sprintf("%x", sha256.Sum256(data))
	if old, err := os.ReadFile(marker); err == nil && string(old) == sum {
		return nil
	}
	if err := a.wine(ctx, a.path("windows/trust.exe"), winePath(cert)).Run(); err != nil {
		return fmt.Errorf("could not trust the local certificate inside Wine: %w", err)
	}
	return os.WriteFile(marker, []byte(sum), 0600)
}

func (a app) dialog(script, message string) *exec.Cmd {
	return exec.Command("/usr/bin/osascript", "-e", "on run argv", "-e", script, "-e", "end run", message, a.path("MSNZap.icns"))
}

func alert(message string) {
	_ = exec.Command("/usr/bin/osascript", "-e", "on run argv", "-e",
		`display dialog (item 1 of argv) with title "MSNZap" buttons {"OK"} default button 1 with icon stop`, "-e", "end run", message).Run()
}
