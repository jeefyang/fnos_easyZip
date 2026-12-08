package identity

import (
	"net/http"
	"testing"
)

func TestParseHeaders(t *testing.T) {
	base := http.Header{
		HeaderUID:      {"1000"},
		HeaderUsername: {"alice"},
		HeaderIsAdmin:  {"false"},
	}

	tests := []struct {
		name       string
		mutate     func(http.Header)
		wantStatus int
		wantUID    int
		wantAdmin  bool
		adminBad   bool
	}{
		{name: "valid", mutate: func(http.Header) {}, wantUID: 1000},
		{name: "admin true", mutate: func(h http.Header) { h.Set(HeaderIsAdmin, "true") }, wantUID: 1000, wantAdmin: true},
		{name: "admin invalid becomes false", mutate: func(h http.Header) { h.Set(HeaderIsAdmin, "yes") }, wantUID: 1000, adminBad: true},
		{name: "missing all", mutate: func(h http.Header) {
			h.Del(HeaderUID)
			h.Del(HeaderUsername)
			h.Del(HeaderIsAdmin)
		}, wantStatus: http.StatusUnauthorized},
		{name: "partial", mutate: func(h http.Header) { h.Del(HeaderUsername) }, wantStatus: http.StatusUnauthorized},
		{name: "invalid uid", mutate: func(h http.Header) { h.Set(HeaderUID, "-1") }, wantStatus: http.StatusUnauthorized},
		{name: "uid too long", mutate: func(h http.Header) { h.Set(HeaderUID, "12345678901") }, wantStatus: http.StatusUnauthorized},
		{name: "multi value", mutate: func(h http.Header) { h.Add(HeaderUID, "1001") }, wantStatus: http.StatusBadRequest},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			h := base.Clone()
			tt.mutate(h)
			id, err := ParseHeaders(h)
			if tt.wantStatus != 0 {
				if err == nil {
					t.Fatalf("ParseHeaders() error = nil, want status %d", tt.wantStatus)
				}
				if err.Status != tt.wantStatus {
					t.Fatalf("status = %d, want %d", err.Status, tt.wantStatus)
				}
				return
			}
			if err != nil {
				t.Fatalf("ParseHeaders() error = %v", err)
			}
			if id.UID != tt.wantUID {
				t.Fatalf("uid = %d, want %d", id.UID, tt.wantUID)
			}
			if id.IsAdmin != tt.wantAdmin {
				t.Fatalf("isAdmin = %v, want %v", id.IsAdmin, tt.wantAdmin)
			}
			if id.AdminInvalid != tt.adminBad {
				t.Fatalf("adminInvalid = %v, want %v", id.AdminInvalid, tt.adminBad)
			}
		})
	}
}

func TestContextRoundTrip(t *testing.T) {
	want := Identity{UID: 1000, Username: "alice", IsAdmin: true}
	ctx := WithContext(t.Context(), want)
	got, ok := FromContext(ctx)
	if !ok {
		t.Fatal("FromContext() ok = false")
	}
	if got != want {
		t.Fatalf("identity = %#v, want %#v", got, want)
	}
	if _, ok := FromContext(t.Context()); ok {
		t.Fatal("FromContext(empty) ok = true")
	}
}
