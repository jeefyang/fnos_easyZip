package main

import (
	"context"
	"encoding/json"
	"errors"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"easyzip/internal/authz"
	"easyzip/internal/httpapi"
	"easyzip/internal/identity"
)

func TestListenPrefersUnixSocket(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "app.sock")
	ln, err := listen(sock, "0.0.0.0:9999")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := ln.Addr().Network(); got != "unix" {
		t.Fatalf("network = %q, want unix", got)
	}
}

func TestListenRejectsPublicTCP(t *testing.T) {
	if ln, err := listen("", "0.0.0.0:9999"); err == nil {
		ln.Close()
		t.Fatal("public TCP listen must be rejected")
	}
}

func TestListenAllowsLoopbackTCP(t *testing.T) {
	ln, err := listen("", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer ln.Close()
	if got := ln.Addr().Network(); got != "tcp" {
		t.Fatalf("network = %q, want tcp", got)
	}
}

func TestSplitListParsesJSONArray(t *testing.T) {
	root := t.TempDir()
	second := filepath.Join(root, "two")
	encoded, err := json.Marshal([]string{root, second, root, "relative/path"})
	if err != nil {
		t.Fatal(err)
	}
	got := splitList(string(encoded))
	if len(got) != 2 || got[0] != filepath.Clean(root) || got[1] != filepath.Clean(second) {
		t.Fatalf("splitList(JSON) = %q, want [%q %q]", got, filepath.Clean(root), filepath.Clean(second))
	}
}

func TestSplitListParsesDelimitedText(t *testing.T) {
	root := t.TempDir()
	second := filepath.Join(root, "two")
	text := root + "\n" + second + ";relative/path" + string(os.PathListSeparator) + root
	got := splitList(text)
	if len(got) != 2 || got[0] != filepath.Clean(root) || got[1] != filepath.Clean(second) {
		t.Fatalf("splitList(text) = %q, want [%q %q]", got, filepath.Clean(root), filepath.Clean(second))
	}
}

func TestSplitListRejectsMalformedJSON(t *testing.T) {
	if got := splitList("[not-json]"); len(got) != 0 {
		t.Fatalf("splitList(malformed) = %q, want empty", got)
	}
}

func TestUnixSocketServesHealthAndContext(t *testing.T) {
	sock := filepath.Join(t.TempDir(), "app.sock")
	ln, err := listen(sock, "")
	if err != nil {
		t.Fatal(err)
	}
	data := t.TempDir()
	srv := &httpapi.Server{
		Version:             "test",
		DataDir:             data,
		TrustGatewayHeaders: true,
		Users:               authz.NewUserDirs(data),
		StartedAt:           time.Now(),
	}
	hs := &http.Server{Handler: srv.Routes()}
	go func() {
		if err := hs.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			t.Logf("serve: %v", err)
		}
	}()
	defer hs.Close()

	client := &http.Client{
		Timeout: 5 * time.Second,
		Transport: &http.Transport{
			DialContext: func(ctx context.Context, network, addr string) (net.Conn, error) {
				return (&net.Dialer{}).DialContext(ctx, "unix", sock)
			},
		},
	}

	var health *http.Response
	for i := 0; i < 50; i++ {
		health, err = client.Get("http://unix/healthz")
		if err == nil {
			break
		}
		time.Sleep(20 * time.Millisecond)
	}
	if err != nil {
		t.Fatalf("healthz: %v", err)
	}
	health.Body.Close()
	if health.StatusCode != http.StatusOK {
		t.Fatalf("healthz status = %d", health.StatusCode)
	}

	req, _ := http.NewRequest(http.MethodGet, "http://unix/api/context", nil)
	req.Header.Set(identity.HeaderUID, "1000")
	req.Header.Set(identity.HeaderUsername, "alice")
	req.Header.Set(identity.HeaderIsAdmin, "false")
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("context status = %d", resp.StatusCode)
	}
	var out struct {
		OK   bool
		Data struct{ UID int }
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.UID != 1000 {
		t.Fatalf("context = %+v", out)
	}
}
