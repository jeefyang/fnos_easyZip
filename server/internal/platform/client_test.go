package platform

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

type fakePlatform struct {
	sock     string
	server   *http.Server
	requests chan map[string]any
	mode     string
}

func startFakePlatform(t *testing.T) *fakePlatform {
	t.Helper()
	dir := t.TempDir()
	sock := filepath.Join(dir, "gateway.sock")
	ln, err := net.Listen("unix", sock)
	if err != nil {
		t.Fatalf("listen unix: %v", err)
	}
	f := &fakePlatform{sock: sock, requests: make(chan map[string]any, 4)}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/trimapp", func(w http.ResponseWriter, r *http.Request) {
		if got := r.Header.Get("Authorization"); got != "Bearer test-token" {
			http.Error(w, "bad auth", http.StatusUnauthorized)
			return
		}
		var req map[string]any
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			http.Error(w, "bad json", http.StatusBadRequest)
			return
		}
		f.requests <- req
		w.Header().Set("Content-Type", "application/json")
		switch f.mode {
		case "http500":
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		case "code1":
			_, _ = w.Write([]byte(`{"reqId":"x","code":1,"msg":"denied","data":null}`))
			return
		}
		switch req["req"] {
		case "trim.file.checkUserACL":
			_, _ = w.Write([]byte(`{"reqId":"x","code":0,"msg":"","data":[{"path":"/vol1/a","readable":true,"writable":false,"deletable":false}]}`))
		case "trim.file.getUserAccessibleFolders":
			_, _ = w.Write([]byte(`{"reqId":"x","code":0,"msg":"","data":{"paths":["/vol1/a","/vol1/b"]}}`))
		default:
			_, _ = w.Write([]byte(`{"reqId":"x","code":0,"msg":"","data":{}}`))
		}
	})
	f.server = &http.Server{Handler: mux}
	go func() { _ = f.server.Serve(ln) }()
	t.Cleanup(func() {
		_ = f.server.Close()
		_ = os.Remove(sock)
	})
	return f
}

func TestCheckUserACL(t *testing.T) {
	f := startFakePlatform(t)
	c := NewClient(f.sock, "test-token", "easyzip")
	got, err := c.CheckUserACL(t.Context(), 1000, []string{"/vol1/a"})
	if err != nil {
		t.Fatalf("CheckUserACL: %v", err)
	}
	if len(got) != 1 || got[0].Path != "/vol1/a" || !got[0].Readable {
		t.Fatalf("acl = %#v", got)
	}
	select {
	case req := <-f.requests:
		if req["req"] != "trim.file.checkUserACL" {
			t.Fatalf("req = %v", req["req"])
		}
		if req["appName"] != "easyzip" {
			t.Fatalf("appName = %v", req["appName"])
		}
		data := req["data"].(map[string]any)
		if data["uid"].(float64) != 1000 {
			t.Fatalf("uid = %v", data["uid"])
		}
	case <-time.After(time.Second):
		t.Fatal("request not recorded")
	}
}

func TestAccessibleFolders(t *testing.T) {
	f := startFakePlatform(t)
	c := NewClient(f.sock, "test-token", "easyzip")
	got, err := c.AccessibleFolders(t.Context(), 1000)
	if err != nil {
		t.Fatalf("AccessibleFolders: %v", err)
	}
	if len(got) != 2 || got[0] != "/vol1/a" || got[1] != "/vol1/b" {
		t.Fatalf("folders = %#v", got)
	}
}

func TestPlatformErrors(t *testing.T) {
	f := startFakePlatform(t)
	c := NewClient(f.sock, "test-token", "easyzip")

	f.mode = "code1"
	if _, err := c.AccessibleFolders(t.Context(), 1000); err == nil {
		t.Fatal("code!=0: want error")
	}
	f.mode = "http500"
	if _, err := c.AccessibleFolders(t.Context(), 1000); err == nil {
		t.Fatal("HTTP 500: want error")
	}
	c = NewClient(f.sock, "", "easyzip")
	if c.Configured() {
		t.Fatal("Configured() = true without token")
	}
	if _, err := c.AccessibleFolders(t.Context(), 1000); err == nil {
		t.Fatal("missing token: want error")
	}
}

func TestRequestIDsAreUnique(t *testing.T) {
	f := startFakePlatform(t)
	c := NewClient(f.sock, "test-token", "easyzip")
	for i := 0; i < 2; i++ {
		if _, err := c.AccessibleFolders(t.Context(), 1000); err != nil {
			t.Fatal(err)
		}
	}
	ids := map[string]bool{}
	for i := 0; i < 2; i++ {
		req := <-f.requests
		id, _ := req["reqId"].(string)
		if id == "" || ids[id] {
			t.Fatalf("bad or duplicate reqId: %q", id)
		}
		ids[id] = true
	}
}

func TestErrorMessagesIncludeRequest(t *testing.T) {
	c := NewClient("/nonexistent.sock", "", "easyzip")
	if err := c.call(context.Background(), "x", nil, nil); err == nil {
		t.Fatal("want error")
	} else if want := "not configured"; !strings.Contains(err.Error(), want) {
		t.Fatalf("error = %q, want contains %q", err, want)
	}
}
