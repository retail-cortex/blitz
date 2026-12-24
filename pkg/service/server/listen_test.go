// Copyright (c) 2026 Ryan McGuinness
// SPDX-License-Identifier: LicenseRef-MITNC-1.0

package server

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"io"
	"io/fs"
	"math/big"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"connectrpc.com/connect"
	"github.com/retail-cortex/blitz/pkg/socket"
	pb "github.com/retail-cortex/blitz/proto/blitz/v1"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// socketDir returns a short directory: Unix socket paths are limited to
// about 104 bytes, and macOS temp directories are long.
func socketDir(t *testing.T) string {
	t.Helper()
	dir, err := os.MkdirTemp("/tmp", "cp")
	require.NoError(t, err)
	t.Cleanup(func() { os.RemoveAll(dir) })
	return dir
}

func TestListenIsPrivateAndSingle(t *testing.T) {
	path := filepath.Join(socketDir(t), "run", "s.sock")
	l, err := socket.Listen(path)
	require.NoError(t, err)
	fi, _ := os.Stat(path)
	assert.Equal(t, fs.FileMode(0o600), fi.Mode().Perm(), "socket mode %v", fi.Mode().Perm())
	fi, _ = os.Stat(filepath.Dir(path))
	assert.Equal(t, fs.FileMode(0o700), fi.Mode().Perm(), "directory mode %v", fi.Mode().Perm())
	_, secondErr := socket.Listen(path)
	assert.ErrorIs(t, secondErr, socket.ErrRunning, "a second service on the socket")

	// A socket left behind by a service that died is replaced.
	l.(interface{ SetUnlinkOnClose(bool) }).SetUnlinkOnClose(false)
	l.Close()
	_, err = os.Lstat(path)
	require.NoError(t, err, "the stale socket stays on disk")
	l, err = socket.Listen(path)
	require.NoError(t, err, "stale socket")
	l.Close()
}

// A connection a client leaves open with nothing to ask is closed, so
// clients that drop theirs can't pile them up in the service.
func TestServeClosesIdleConnections(t *testing.T) {
	old := idleTimeout
	idleTimeout = 100 * time.Millisecond
	t.Cleanup(func() { idleTimeout = old })
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := socket.Listen(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	t.Cleanup(cancel)
	go func() { _ = Serve(ctx, l, New(nil).Handler(), time.Second) }()

	conn, err := net.Dial("unix", path)
	require.NoError(t, err)
	defer conn.Close()
	_, err = io.WriteString(conn, "POST /blitz.v1.WorkspaceService/GetServiceInfo HTTP/1.1\r\nHost: blitz\r\nContent-Type: application/json\r\nContent-Length: 2\r\n\r\n{}")
	require.NoError(t, err)
	res, err := http.ReadResponse(bufio.NewReader(conn), nil)
	require.NoError(t, err)
	_, _ = io.Copy(io.Discard, res.Body)
	res.Body.Close()
	assert.Equal(t, http.StatusOK, res.StatusCode)

	// Kept open after the answer, the connection is closed once idle.
	require.NoError(t, conn.SetReadDeadline(time.Now().Add(5*time.Second)))
	_, err = conn.Read(make([]byte, 1))
	assert.ErrorIs(t, err, io.EOF, "the service closed the idle connection")
}

func TestServeOverTheSocket(t *testing.T) {
	_, s := serve(t, nil)
	path := filepath.Join(socketDir(t), "s.sock")
	l, err := socket.Listen(path)
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- Serve(ctx, l, s.Handler(), time.Second) }()

	c := pb.NewWorkspaceServiceClient(socket.Client(path), socket.BaseURL)
	res, err := c.GetModel(context.Background(), connect.NewRequest(&pb.GetModelRequest{Workspace: t.TempDir()}))
	require.NoError(t, err, "over the socket: %v", res)
	require.NotEqual(t, "", res.Msg.Name, "over the socket: %v %v", res, err)
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err, "serve")
	case <-time.After(5 * time.Second):
		t.Fatal("serve didn't stop")
	}
}

// ServePlain answers HTTP/1.1 and cleartext HTTP/2 (h2c), as a front end
// that ends TLS itself sends either, and stops with its context.
func TestServePlain(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServePlain(ctx, l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.Proto)
		}), time.Second)
	}()
	url := "http://" + l.Addr().String() + "/"
	for name, protocols := range map[string]func(*http.Protocols){
		"HTTP/1.1": func(p *http.Protocols) { p.SetHTTP1(true) },
		"HTTP/2.0": func(p *http.Protocols) { p.SetUnencryptedHTTP2(true) },
	} {
		tr := &http.Transport{Protocols: new(http.Protocols)}
		protocols(tr.Protocols)
		res, err := (&http.Client{Transport: tr}).Get(url)
		require.NoError(t, err, name)
		body, _ := io.ReadAll(res.Body)
		res.Body.Close()
		assert.Equal(t, name, string(body))
		tr.CloseIdleConnections()
	}
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("ServePlain didn't stop")
	}
}

func selfSignedTLSConfig(t *testing.T) (*tls.Config, *x509.CertPool) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		Subject:      pkix.Name{CommonName: "127.0.0.1"},
		IPAddresses:  []net.IP{net.ParseIP("127.0.0.1")},
		NotBefore:    time.Now().Add(-time.Hour),
		NotAfter:     time.Now().Add(time.Hour),
		KeyUsage:     x509.KeyUsageDigitalSignature,
		ExtKeyUsage:  []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	cert, err := x509.ParseCertificate(der)
	require.NoError(t, err)
	pool := x509.NewCertPool()
	pool.AddCert(cert)
	return &tls.Config{
		Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: key}},
		NextProtos:   []string{"h2", "http/1.1"},
	}, pool
}

func TestServeTLS(t *testing.T) {
	srvTLS, pool := selfSignedTLSConfig(t)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- ServeTLS(ctx, l, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			_, _ = io.WriteString(w, r.Proto)
		}), srvTLS, time.Second)
	}()

	url := "https://" + l.Addr().String() + "/"
	cases := []struct {
		name  string
		setup func(*http.Protocols)
	}{
		{name: "HTTP/1.1", setup: func(p *http.Protocols) { p.SetHTTP1(true) }},
		{name: "HTTP/2.0", setup: func(p *http.Protocols) { p.SetHTTP2(true) }},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			tr := &http.Transport{
				TLSClientConfig: &tls.Config{RootCAs: pool},
				Protocols:       new(http.Protocols),
			}
			tc.setup(tr.Protocols)
			defer tr.CloseIdleConnections()
			res, err := (&http.Client{Transport: tr}).Get(url)
			require.NoError(t, err)
			body, _ := io.ReadAll(res.Body)
			res.Body.Close()
			assert.Equal(t, tc.name, string(body))
		})
	}
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("ServeTLS didn't stop")
	}
}

func TestServeUntilClosedListener(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	require.NoError(t, l.Close())
	err = Serve(context.Background(), l, http.NotFoundHandler(), time.Second)
	assert.ErrorIs(t, err, net.ErrClosed)
}

func TestServeUntilShutdownTimeout(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	started := make(chan struct{})
	release := make(chan struct{})
	t.Cleanup(func() { close(release) })

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- Serve(ctx, l, http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			close(started)
			<-release
			w.WriteHeader(http.StatusOK)
		}), 20*time.Millisecond)
	}()

	reqDone := make(chan struct{})
	go func() {
		defer close(reqDone)
		resp, reqErr := http.Get("http://" + l.Addr().String() + "/")
		if reqErr == nil {
			resp.Body.Close()
		}
	}()
	<-started
	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(5 * time.Second):
		t.Fatal("Serve didn't force-close on shutdown timeout")
	}
	<-reqDone
}
