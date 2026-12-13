package main

import (
	"context"
	"crypto/rand"
	"crypto/rsa"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"flag"
	"fmt"
	"log"
	"math/big"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"whatsmsn/internal/bridge"
	"whatsmsn/internal/msnweb"
	"whatsmsn/internal/msnwire"
	"whatsmsn/internal/pairui"
	"whatsmsn/internal/wa"
)

func secret(n int) string { b := make([]byte, n); rand.Read(b); return hex.EncodeToString(b) }
func create(path string, data []byte) error {
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(data); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err = f.Close(); err != nil {
		os.Remove(path)
	}
	return err
}
func storedSecret(dir, name string, n int) (string, error) {
	p := filepath.Join(dir, name)
	v, err := os.ReadFile(p)
	if errors.Is(err, os.ErrNotExist) {
		s := secret(n)
		return s, create(p, []byte(s))
	}
	if err != nil {
		return "", err
	}
	s := string(v)
	if _, err := hex.DecodeString(s); err != nil || len(s) != 2*n {
		return "", fmt.Errorf("invalid stored %s", name)
	}
	return s, nil
}
func initTLS(cert, key string) error {
	if _, err := os.Stat(cert); err == nil {
		_, err = tls.LoadX509KeyPair(cert, key)
		return err
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	k, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		return err
	}
	sn, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now()
	leaf := x509.Certificate{SerialNumber: sn, Subject: pkix.Name{CommonName: "WhatsMSN local Messenger"}, NotBefore: now.Add(-5 * time.Minute), NotAfter: now.AddDate(1, 0, 0), BasicConstraintsValid: true, IsCA: false, KeyUsage: x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, DNSNames: []string{"localhost"}, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}}
	der, err := x509.CreateCertificate(rand.Reader, &leaf, &leaf, &k.PublicKey, k)
	if err != nil {
		return err
	}
	err = create(key, pem.EncodeToMemory(&pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(k)}))
	if err != nil {
		return err
	}
	if err = create(cert, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})); err != nil {
		os.Remove(key)
		return err
	}
	return nil
}
func listen(addr string) (net.Listener, error) {
	host, _, err := net.SplitHostPort(addr)
	if err != nil || host != "127.0.0.1" {
		return nil, fmt.Errorf("requires literal 127.0.0.1 and port: %q", addr)
	}
	return net.Listen("tcp4", addr)
}
func browser(url string) error {
	var c *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		c = exec.Command("rundll32.exe", "url.dll,FileProtocolHandler", url)
	case "darwin":
		c = exec.Command("open", url)
	default:
		c = exec.Command("xdg-open", url)
	}
	if err := c.Start(); err != nil {
		return err
	}
	return c.Process.Release()
}
func server(h http.Handler) *http.Server {
	return &http.Server{Handler: h, ReadHeaderTimeout: 8 * time.Second, ReadTimeout: 30 * time.Second, WriteTimeout: 90 * time.Second, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32768}
}
func run() error {
	base := os.Getenv("LOCALAPPDATA")
	if base == "" {
		var err error
		base, err = os.UserConfigDir()
		if err != nil {
			return err
		}
	}
	dir := flag.String("data", filepath.Join(base, "WhatsMSN"), "private per-user session directory")
	msnp := flag.String("msnp", "127.0.0.1:1863", "Messenger notification/switchboard address")
	web := flag.String("web", "127.0.0.1:443", "Messenger HTTPS address")
	plain := flag.String("http", "127.0.0.1:80", "legacy configuration HTTP address")
	cert := flag.String("cert", "", "loopback TLS certificate PEM")
	key := flag.String("key", "", "loopback TLS private key PEM")
	provision := flag.Bool("init-tls", false, "create a non-CA loopback leaf and exit; does not change Windows trust")
	noBrowser := flag.Bool("no-browser", false, "print the private pairing URL without opening it")
	followMessenger := flag.Bool("follow-messenger", false, "read Messenger PID from launcher stdin and stop when it exits")
	flag.Parse()
	if err := os.MkdirAll(*dir, 0700); err != nil {
		return err
	}
	if *cert == "" {
		*cert = filepath.Join(*dir, "loopback-cert.pem")
	}
	if *key == "" {
		*key = filepath.Join(*dir, "loopback-key.pem")
	}
	if *provision {
		return initTLS(*cert, *key)
	}
	pair, err := tls.LoadX509KeyPair(*cert, *key)
	if err != nil {
		return fmt.Errorf("local TLS: %w (run Windows setup first)", err)
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	if err != nil {
		return err
	}
	if err = leaf.VerifyHostname("127.0.0.1"); err != nil {
		return err
	}
	if leaf.IsCA || !time.Now().Before(leaf.NotAfter) {
		return errors.New("invalid or expired loopback leaf: renew using Windows setup")
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM) // SIGTERM: Windows console close, logoff and shutdown
	defer cancel()
	if *followMessenger {
		// The launcher starts Messenger only after this bridge is listening.
		// EOF before the PID means startup failed. Never leave an orphan.
		go func() {
			defer cancel()
			var pid int
			if _, err := fmt.Fscan(os.Stdin, &pid); err != nil || pid <= 0 {
				return
			}
			if client, err := os.FindProcess(pid); err == nil {
				_, _ = client.Wait()
			}
		}()
	}
	ns, err := listen(*msnp)
	if err != nil {
		return err
	}
	defer ns.Close()
	h, err := bridge.Open(*dir)
	if err != nil {
		return err
	}
	defer h.Close()
	secure, err := listen(*web)
	if err != nil {
		return err
	}
	defer secure.Close()
	config, err := listen(*plain)
	if err != nil {
		return err
	}
	defer config.Close()
	local, err := listen("127.0.0.1:0")
	if err != nil {
		return err
	}
	defer local.Close()
	// The legacy sign-in form truncates long passwords; its token-signing key is independent.
	pass, err := storedSecret(*dir, "messenger-password", 8)
	if err != nil {
		return err
	}
	root, err := storedSecret(*dir, "messenger-ticket-key", 32)
	if err != nil {
		return err
	}
	webURL := "https://" + strings.TrimSuffix(secure.Addr().String(), ":443")
	cfg := bridge.Config{Email: "me@whatsmsn.invalid", Password: pass, Ticket: root, WebURL: webURL, MSNPAddr: ns.Addr().String()}
	waClient, err := wa.Open(ctx, *dir, h)
	if err != nil {
		return err
	}
	defer waClient.Close()
	h.SetTransport(waClient)
	page := pairui.New(local.Addr().String(), secret(32), cfg.Email, pass, waClient.Status)
	page.EnableHistory(h, waClient.RequestHistory, waClient.RequestRecentHistory)
	recovery := wa.NewRecovery(waClient, h)
	defer recovery.Close()
	page.EnableRecovery(ctx, recovery)
	ui := server(page)
	soap := server(msnweb.New(h, cfg))
	soap.TLSConfig = &tls.Config{Certificates: []tls.Certificate{pair}, MinVersion: tls.VersionTLS12}
	discovery := server(soap.Handler)
	defer ui.Close()
	defer discovery.Close()
	defer soap.Close()
	errs := make(chan error, 5)
	go func() { errs <- ui.Serve(local) }()
	go func() { errs <- soap.Serve(tls.NewListener(secure, soap.TLSConfig)) }()
	go func() { errs <- discovery.Serve(config) }()
	go func() { errs <- msnwire.Serve(ctx, ns, h, cfg, ownerPictureOnSignIn(h, cfg.Email)) }()
	go h.Run(ctx)
	fmt.Println("Private pairing window (do not share this URL):", page.URL())
	if !*noBrowser {
		if err = browser(page.URL()); err != nil {
			log.Print("Open the pairing URL above in a browser on this PC.")
		}
	}
	if err = waClient.Start(ctx, page.SetQR); err != nil {
		return fmt.Errorf("WhatsApp connection: %w", err)
	}
	select {
	case <-ctx.Done():
		return nil
	case err = <-h.Errors():
		cancel()
		return fmt.Errorf("contact store: %w", err)
	case err = <-errs:
		cancel()
		return err
	}
}
func main() {
	if err := run(); err != nil {
		log.Print(err)
		os.Exit(1)
	}
}
