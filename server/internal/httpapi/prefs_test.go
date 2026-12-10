package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"easyzip/internal/store"
)

func newPrefsServer(t *testing.T) *Server {
	t.Helper()
	s := newT3Server(t)
	st, err := store.New(s.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Store = st
	return s
}

func prefsRequest(t *testing.T, s *Server, method, body string) *httptest.ResponseRecorder {
	t.Helper()
	var reader *strings.Reader
	if body == "" {
		reader = strings.NewReader("")
	} else {
		reader = strings.NewReader(body)
	}
	req := httptest.NewRequest(method, "/api/prefs", reader)
	setGatewayHeaders(req, "1000", "alice", "false")
	return serveT3(s, req)
}

func TestPrefsDefaultsAndPatch(t *testing.T) {
	s := newPrefsServer(t)
	rec := prefsRequest(t, s, http.MethodGet, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("get status = %d body=%s", rec.Code, rec.Body.String())
	}
	var got struct {
		Data store.Prefs
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Data.SmartExtract || got.Data.DeleteAfter || !got.Data.TryVault || got.Data.Theme != store.ThemeLight ||
		got.Data.Encoding != store.EncodingAuto {
		t.Fatalf("defaults = %+v", got.Data)
	}

	rec = prefsRequest(t, s, http.MethodPut, `{"theme":"dark","smartExtract":false,"deleteAfter":true,"tryVault":false,"encoding":"big5","defaultDir":"/vol1/下载"}`)
	if rec.Code != http.StatusOK {
		t.Fatalf("put status = %d body=%s", rec.Code, rec.Body.String())
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Theme != store.ThemeDark || got.Data.SmartExtract || !got.Data.DeleteAfter ||
		got.Data.TryVault || got.Data.Encoding != "big5" || got.Data.DefaultDir != "/vol1/下载" {
		t.Fatalf("saved = %+v", got.Data)
	}

	// 只带一个字段的更新不应清掉其它字段。
	partial := prefsRequest(t, s, http.MethodPut, `{"theme":"light"}`)
	if partial.Code != http.StatusOK {
		t.Fatalf("partial put status = %d body=%s", partial.Code, partial.Body.String())
	}
	if err := json.Unmarshal(partial.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if got.Data.Theme != store.ThemeLight || !got.Data.DeleteAfter || got.Data.TryVault ||
		got.Data.DefaultDir != "/vol1/下载" {
		t.Fatalf("partial = %+v body=%s", got.Data, partial.Body.String())
	}

	// tryVault 可以单独改回 true。
	toggle := prefsRequest(t, s, http.MethodPut, `{"tryVault":true}`)
	if toggle.Code != http.StatusOK {
		t.Fatalf("tryVault put status = %d body=%s", toggle.Code, toggle.Body.String())
	}
	if err := json.Unmarshal(toggle.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !got.Data.TryVault {
		t.Fatalf("tryVault = %v body=%s", got.Data.TryVault, toggle.Body.String())
	}
}

func TestPrefsRejectsInvalidValues(t *testing.T) {
	s := newPrefsServer(t)
	cases := []string{
		`{"theme":"blue"}`,
		`{"encoding":"latin1"}`,
		`{"defaultDir":"relative/path"}`,
		`not-json`,
	}
	for _, body := range cases {
		if rec := prefsRequest(t, s, http.MethodPut, body); rec.Code != http.StatusBadRequest {
			t.Errorf("body %s status = %d", body, rec.Code)
		}
	}
}

func TestPrefsRequiresIdentity(t *testing.T) {
	s := newPrefsServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/prefs", nil)
	if rec := serveT3(s, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d", rec.Code)
	}
}
