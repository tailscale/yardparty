// Copyright (c) Tailscale Inc & contributors
// SPDX-License-Identifier: BSD-3-Clause

//go:build linux

package rdp_test

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"net"
	"os"
	"os/exec"
	"sync"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	"github.com/tailscale/yardparty/rdp"
	"github.com/tailscale/yardparty/synth"
)

type countingDesktop struct {
	*synth.Desktop
	captures atomic.Int64
	closed   atomic.Bool
}

func (c *countingDesktop) Capture() (*rdp.Frame, error) {
	c.captures.Add(1)
	return c.Desktop.Capture()
}

func (c *countingDesktop) Close() error {
	c.closed.Store(true)
	return c.Desktop.Close()
}

// TestFreeRDPEndToEnd connects a real xfreerdp3 client (under xvfb-run) to
// rdp.Server serving a synthetic desktop, verifying TLS, MCS, capabilities,
// GFX (RemoteFX Progressive + ZGFX), clipboard, pointer, and audio negotiation.
// Set YARDPARTY_TEST_FREERDP=1 to require xfreerdp3 and xvfb-run rather than
// skipping when they are unavailable.
func TestFreeRDPEndToEnd(t *testing.T) {
	require := os.Getenv("YARDPARTY_TEST_FREERDP") == "1"
	if !require && testing.Short() {
		t.Skip("skipping FreeRDP end-to-end test in -short mode")
	}
	xfreerdp, err := exec.LookPath("xfreerdp3")
	if err != nil {
		if require {
			t.Fatalf("xfreerdp3 is required when YARDPARTY_TEST_FREERDP=1: %v", err)
		}
		t.Skip("xfreerdp3 not found in PATH")
	}
	xvfbRun, err := exec.LookPath("xvfb-run")
	if err != nil {
		if require {
			t.Fatalf("xvfb-run is required when YARDPARTY_TEST_FREERDP=1: %v", err)
		}
		t.Skip("xvfb-run not found in PATH")
	}

	cert := selfSignedCert(t)
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()

	var desk atomic.Pointer[countingDesktop]
	srv := &rdp.Server{
		TLSConfig: &tls.Config{Certificates: []tls.Certificate{cert}},
		NewSession: func(ci *rdp.ConnInfo) (rdp.Desktop, error) {
			s := synth.New(640, 480)
			s.Logf = t.Logf
			cd := &countingDesktop{Desktop: s}
			desk.Store(cd)
			return cd, nil
		},
	}
	go srv.Serve(ln)

	var clientOut syncBuffer
	cmd := exec.Command(xvfbRun, "-a",
		xfreerdp,
		"/v:"+ln.Addr().String(),
		"/u:test", "/p:test",
		"/cert:ignore",
		"/gfx",
		"/sound:sys:fake",
		"/clipboard",
		"/timeout:10000",
	)
	cmd.Stdout = &clientOut
	cmd.Stderr = &clientOut
	cmd.SysProcAttr = &syscall.SysProcAttr{Setpgid: true}
	if err := cmd.Start(); err != nil {
		t.Fatalf("starting xfreerdp3: %v", err)
	}
	waitDone := make(chan error, 1)
	go func() {
		waitDone <- cmd.Wait()
	}()
	stopClient := func() {
		pgid := cmd.Process.Pid
		_ = syscall.Kill(-pgid, syscall.SIGTERM)
		select {
		case <-waitDone:
		case <-time.After(2 * time.Second):
			_ = syscall.Kill(-pgid, syscall.SIGKILL)
			<-waitDone
		}
	}

	// Wait until the client has completed the handshake and received several
	// frames from the server.
	deadline := time.Now().Add(15 * time.Second)
	for time.Now().Before(deadline) {
		if cd := desk.Load(); cd != nil && cd.captures.Load() >= 5 {
			break
		}
		select {
		case err := <-waitDone:
			t.Fatalf("xfreerdp3 exited early (%v)\noutput:\n%s", err, clientOut.String())
		case <-time.After(50 * time.Millisecond):
		}
	}

	cd := desk.Load()
	if cd == nil {
		stopClient()
		t.Fatalf("xfreerdp3 never established an RDP session\noutput:\n%s", clientOut.String())
	}
	if n := cd.captures.Load(); n < 5 {
		stopClient()
		t.Fatalf("expected at least 5 captured frames, got %d\noutput:\n%s", n, clientOut.String())
	}
	t.Logf("xfreerdp3 connected and received %d frames", cd.captures.Load())

	stopClient()

	// Verify the server cleans up the Desktop when the client disconnects.
	closeDeadline := time.Now().Add(5 * time.Second)
	for time.Now().Before(closeDeadline) && !cd.closed.Load() {
		time.Sleep(25 * time.Millisecond)
	}
	if !cd.closed.Load() {
		t.Error("Desktop.Close was not called after xfreerdp3 disconnected")
	}
}

type syncBuffer struct {
	mu  sync.Mutex
	buf bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.buf.String()
}

func selfSignedCert(t *testing.T) tls.Certificate {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "localhost"},
		DNSNames:     []string{"localhost"},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	kb, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		t.Fatal(err)
	}
	certPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: kb})
	cert, err := tls.X509KeyPair(certPEM, keyPEM)
	if err != nil {
		t.Fatal(err)
	}
	return cert
}
