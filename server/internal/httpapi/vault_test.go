package httpapi

import (
	"bytes"
	"encoding/json"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"testing"

	"easyzip/internal/store"
	"easyzip/internal/vault"
)

func newVaultServer(t *testing.T) *Server {
	t.Helper()
	s := newT3Server(t)
	st, err := store.New(s.DataDir)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	s.Vault = vault.New(st)
	return s
}

type vaultResponse struct {
	OK    bool            `json:"ok"`
	Data  json.RawMessage `json:"data"`
	Error *Error          `json:"error"`
}

func decodeVault(t *testing.T, rec *httptest.ResponseRecorder) vaultResponse {
	t.Helper()
	var out vaultResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v body=%s", err, rec.Body.String())
	}
	return out
}

func vaultRequest(method, path, uid string, body *bytes.Buffer, contentType string) *http.Request {
	var req *http.Request
	if body == nil {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, body)
	}
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	setGatewayHeaders(req, uid, "user-"+uid, "false")
	return req
}

func TestVaultHTTPCRUD(t *testing.T) {
	s := newVaultServer(t)

	rec := serveT3(s, vaultRequest(http.MethodGet, "/api/vault", "1000", nil, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("GET empty = %d %s", rec.Code, rec.Body.String())
	}
	var entries []vault.Entry
	if err := json.Unmarshal(decodeVault(t, rec).Data, &entries); err != nil || len(entries) != 0 {
		t.Fatalf("empty entries = %+v err=%v", entries, err)
	}

	body := bytes.NewBufferString(`{"password":"pw","tags":["home"],"note":"n"}`)
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault", "1000", body, "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("POST = %d %s", rec.Code, rec.Body.String())
	}
	var created struct {
		Entry vault.Entry `json:"entry"`
	}
	if err := json.Unmarshal(decodeVault(t, rec).Data, &created); err != nil {
		t.Fatalf("decode created: %v", err)
	}
	if created.Entry.ID == "" || created.Entry.Password != "pw" || len(created.Entry.Tags) != 1 {
		t.Fatalf("created = %+v", created.Entry)
	}

	dup := bytes.NewBufferString(`{"password":"pw","tags":["home"]}`)
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault", "1000", dup, "application/json"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("duplicate password in same category = %d %s", rec.Code, rec.Body.String())
	}
	if resp := decodeVault(t, rec); resp.Error == nil || resp.Error.Code != "INVALID_REQUEST" {
		t.Fatalf("duplicate error = %+v", resp.Error)
	}

	sameOtherCat := bytes.NewBufferString(`{"password":"pw","tags":["work"]}`)
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault", "1000", sameOtherCat, "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("same password other category = %d %s", rec.Code, rec.Body.String())
	}

	other := bytes.NewBufferString(`{"password":"other"}`)
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault", "1000", other, "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("second entry = %d %s", rec.Code, rec.Body.String())
	}

	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault", "1000", nil, ""))
	if err := json.Unmarshal(decodeVault(t, rec).Data, &entries); err != nil || len(entries) != 3 || entries[0].Password != "pw" || entries[1].Password != "pw" || entries[2].Password != "other" {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}

	rec = serveT3(s, vaultRequest(http.MethodDelete, "/api/vault/"+created.Entry.ID, "1000", nil, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("DELETE = %d %s", rec.Code, rec.Body.String())
	}
	rec = serveT3(s, vaultRequest(http.MethodDelete, "/api/vault/"+created.Entry.ID, "1000", nil, ""))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("DELETE missing = %d %s", rec.Code, rec.Body.String())
	}
}

func TestVaultHTTPImportExportAndIsolation(t *testing.T) {
	s := newVaultServer(t)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", "vault.csv")
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}
	if _, err := part.Write([]byte("name,password,tags,note\nA,1,x|y,n\nB,2,,\n")); err != nil {
		t.Fatalf("write csv: %v", err)
	}
	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}
	rec := serveT3(s, vaultRequest(http.MethodPost, "/api/vault/import", "2000", &buf, mw.FormDataContentType()))
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	var result vault.ImportResult
	if err := json.Unmarshal(decodeVault(t, rec).Data, &result); err != nil {
		t.Fatalf("decode import: %v", err)
	}
	if result.Imported != 2 || result.Total != 2 {
		t.Fatalf("import result = %+v", result)
	}

	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault/export", "2000", nil, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("export = %d %s", rec.Code, rec.Body.String())
	}
	if got := rec.Header().Get("Content-Disposition"); got == "" {
		t.Fatal("export should be offered as a download")
	}
	var exp vault.Export
	if err := json.Unmarshal(decodeVault(t, rec).Data, &exp); err != nil {
		t.Fatalf("decode export: %v", err)
	}
	if len(exp.Entries) != 2 || exp.Entries[0].Password == "" {
		t.Fatalf("export = %+v", exp)
	}

	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault", "2001", nil, ""))
	var other []vault.Entry
	if err := json.Unmarshal(decodeVault(t, rec).Data, &other); err != nil || len(other) != 0 {
		t.Fatalf("user isolation failed: %+v err=%v", other, err)
	}
}

func TestVaultHTTPImportRawJSON(t *testing.T) {
	s := newVaultServer(t)
	body := bytes.NewBufferString(`[{"name":"A","password":"1"}]`)
	rec := serveT3(s, vaultRequest(http.MethodPost, "/api/vault/import?format=json", "2100", body, "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("raw import = %d %s", rec.Code, rec.Body.String())
	}
	var result vault.ImportResult
	if err := json.Unmarshal(decodeVault(t, rec).Data, &result); err != nil || result.Imported != 1 {
		t.Fatalf("raw import result = %+v err=%v", result, err)
	}
}

func TestVaultHTTPBatchCategoryAndDelete(t *testing.T) {
	s := newVaultServer(t)
	body := bytes.NewBufferString(`["pw-a", "pw-b", "pw-c"]`)
	rec := serveT3(s, vaultRequest(http.MethodPost, "/api/vault/import?format=json", "2300", body, "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("import = %d %s", rec.Code, rec.Body.String())
	}
	var result vault.ImportResult
	if err := json.Unmarshal(decodeVault(t, rec).Data, &result); err != nil || result.Imported != 3 || len(result.ImportedIDs) != 3 || !result.NeedsCategory {
		t.Fatalf("import result = %+v err=%v", result, err)
	}
	ids := result.ImportedIDs

	catBody, _ := json.Marshal(map[string]any{"ids": ids[:2], "category": "新分类"})
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault/category", "2300", bytes.NewBuffer(catBody), "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("category = %d %s", rec.Code, rec.Body.String())
	}
	var updated struct {
		Updated int `json:"updated"`
	}
	if err := json.Unmarshal(decodeVault(t, rec).Data, &updated); err != nil || updated.Updated != 2 {
		t.Fatalf("category response = %+v err=%v", updated, err)
	}

	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault", "2300", nil, ""))
	var entries []vault.Entry
	if err := json.Unmarshal(decodeVault(t, rec).Data, &entries); err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}
	if entries[0].Tags[0] != "新分类" || entries[1].Tags[0] != "新分类" || entries[2].Tags[0] != "default" {
		t.Fatalf("tags after category = %+v", entries)
	}

	delBody, _ := json.Marshal(map[string]any{"ids": []string{ids[0], ids[2], "missing"}})
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault/delete", "2300", bytes.NewBuffer(delBody), "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("batch delete = %d %s", rec.Code, rec.Body.String())
	}
	var deleted struct {
		Deleted int `json:"deleted"`
	}
	if err := json.Unmarshal(decodeVault(t, rec).Data, &deleted); err != nil || deleted.Deleted != 2 {
		t.Fatalf("batch delete response = %+v err=%v", deleted, err)
	}
	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault", "2300", nil, ""))
	if err := json.Unmarshal(decodeVault(t, rec).Data, &entries); err != nil || len(entries) != 1 || entries[0].ID != ids[1] {
		t.Fatalf("entries after delete = %+v err=%v", entries, err)
	}

	empty := bytes.NewBufferString(`{"ids":[]}`)
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault/delete", "2300", empty, "application/json"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty batch delete = %d %s", rec.Code, rec.Body.String())
	}
}

func TestVaultHTTPValidation(t *testing.T) {
	s := newVaultServer(t)
	body := bytes.NewBufferString(`{}`)
	rec := serveT3(s, vaultRequest(http.MethodPost, "/api/vault", "2200", body, "application/json"))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("empty password = %d %s", rec.Code, rec.Body.String())
	}
	if resp := decodeVault(t, rec); resp.Error == nil || resp.Error.Message != "密码不能为空" {
		t.Fatalf("validation error = %+v", resp.Error)
	}

	body = bytes.NewBufferString(`{"password":"only-password"}`)
	rec = serveT3(s, vaultRequest(http.MethodPost, "/api/vault", "2200", body, "application/json"))
	if rec.Code != http.StatusOK {
		t.Fatalf("password only = %d %s", rec.Code, rec.Body.String())
	}
	created := decodeVault(t, rec)
	var payload struct {
		Entry vault.Entry `json:"entry"`
	}
	if err := json.Unmarshal(created.Data, &payload); err != nil {
		t.Fatalf("decode created: %v body=%s", err, rec.Body.String())
	}
	if payload.Entry.Password != "only-password" || payload.Entry.ID == "" {
		t.Fatalf("created entry = %+v", payload.Entry)
	}

	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault/export", "2200", nil, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("empty export = %d", rec.Code)
	}

	rec = serveT3(s, vaultRequest(http.MethodGet, "/api/vault", "0", nil, ""))
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("uid 0 = %d, want 401", rec.Code)
	}
}
