package httpapi

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"easyzip/internal/authz"
	"easyzip/internal/engine"
	"easyzip/internal/store"
)

var gbkRawName = []byte{0xB2, 0xE2, 0xCA, 0xD4, 0xCE, 0xC4, 0xBC, 0xFE, '.', 't', 'x', 't'}

type fakeLister struct {
	res  engine.ListResult
	err  error
	reqs []engine.ListRequest

	extract    func(context.Context, engine.ExtractRequest) error
	extractReq []engine.ExtractRequest
}

func (f *fakeLister) List(_ context.Context, req engine.ListRequest) (engine.ListResult, error) {
	f.reqs = append(f.reqs, req)
	if f.err != nil {
		return engine.ListResult{}, f.err
	}
	return f.res, nil
}

func (f *fakeLister) Extract(ctx context.Context, req engine.ExtractRequest, _ func(engine.Progress)) error {
	f.extractReq = append(f.extractReq, req)
	if f.extract != nil {
		return f.extract(ctx, req)
	}
	return nil
}

func newArchiveServer(t *testing.T) (*Server, *fakeLister, string) {
	t.Helper()
	s := newT3Server(t)
	root := s.Guard.Roots()[0]
	s.Access = authz.New(s.Guard, &fakeACL{allow: true})
	lister := &fakeLister{res: engine.ListResult{
		Encoding:   "gb18030",
		Confidence: 1,
		NeedsFix:   true,
		Entries: []engine.Entry{
			{Name: "normal.txt", NameRaw: []byte("normal.txt"), Size: 4},
			{NameRaw: gbkRawName, Size: 8},
		},
	}}
	s.Engine = lister
	st, err := store.New(s.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Store = st
	archive := filepath.Join(root, "a.7z")
	if err := os.WriteFile(archive, []byte("archive-bytes"), 0o600); err != nil {
		t.Fatal(err)
	}
	return s, lister, archive
}

func archiveEntriesRequest(t *testing.T, s *Server, archive, query string) *httptest.ResponseRecorder {
	t.Helper()
	p := "/api/archives/entries?path=" + url.QueryEscape(archive)
	if query != "" {
		p += "&" + query
	}
	req := httptest.NewRequest(http.MethodGet, p, nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	return serveT3(s, req)
}

func TestArchiveEntriesReturnsEncodingFields(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	rec := archiveEntriesRequest(t, s, archive, "")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		OK   bool
		Data archiveEntriesData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.OK || out.Data.Total != 2 || out.Data.EncodingDetected != "gb18030" ||
		out.Data.Confidence != 1 || !out.Data.NeedsFix || out.Data.EncodingManual {
		t.Fatalf("data = %+v", out.Data)
	}
	if out.Data.Fingerprint == "" {
		t.Fatal("fingerprint should be returned for PATCH")
	}
	if got := out.Data.Entries[1].NameDisplay; got != "测试文件.txt" {
		t.Fatalf("nameDisplay = %q", got)
	}
	if string(out.Data.Entries[1].NameRaw) != string(gbkRawName) {
		t.Fatalf("nameRaw = %x", out.Data.Entries[1].NameRaw)
	}
	if len(lister.reqs) != 1 || lister.reqs[0].Archive != filepath.Clean(archive) {
		t.Fatalf("lister reqs = %+v", lister.reqs)
	}
}

func TestArchiveEntriesPagination(t *testing.T) {
	s, _, archive := newArchiveServer(t)
	rec := archiveEntriesRequest(t, s, archive, "offset=1&limit=1")
	var out struct {
		Data archiveEntriesData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if len(out.Data.Entries) != 1 || out.Data.Entries[0].Index != 1 || out.Data.Offset != 1 || out.Data.Limit != 1 {
		t.Fatalf("page = %+v", out.Data)
	}
	bad := archiveEntriesRequest(t, s, archive, "limit=0")
	if bad.Code != http.StatusBadRequest {
		t.Fatalf("limit=0 status = %d", bad.Code)
	}
}

func TestArchiveEncodingPatchRemembered(t *testing.T) {
	s, _, archive := newArchiveServer(t)
	rec := archiveEntriesRequest(t, s, archive, "")
	var listOut struct {
		Data archiveEntriesData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &listOut); err != nil {
		t.Fatal(err)
	}
	fp := listOut.Data.Fingerprint
	body := `{"fingerprint":"` + fp + `","encoding":"big5"}`
	req := httptest.NewRequest(http.MethodPatch, "/api/archives/encoding", strings.NewReader(body))
	setGatewayHeaders(req, "1000", "alice", "false")
	patch := serveT3(s, req)
	if patch.Code != http.StatusOK {
		t.Fatalf("patch status = %d body=%s", patch.Code, patch.Body.String())
	}
	// 刷新列表：未带 encoding 参数也应读回记住的手动选择。
	again := archiveEntriesRequest(t, s, archive, "")
	var out struct {
		Data archiveEntriesData
	}
	if err := json.Unmarshal(again.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if !out.Data.EncodingManual || out.Data.EncodingDetected != "big5" || out.Data.Confidence != 1 {
		t.Fatalf("remembered encoding = %+v", out.Data)
	}

	// auto 清除记忆，回到自动判定。
	clearBody := `{"fingerprint":"` + fp + `","encoding":"auto"}`
	req = httptest.NewRequest(http.MethodPatch, "/api/archives/encoding", strings.NewReader(clearBody))
	setGatewayHeaders(req, "1000", "alice", "false")
	if rec := serveT3(s, req); rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d body=%s", rec.Code, rec.Body.String())
	}
	after := archiveEntriesRequest(t, s, archive, "")
	if err := json.Unmarshal(after.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.EncodingManual || out.Data.EncodingDetected != "gb18030" {
		t.Fatalf("after clear = %+v", out.Data)
	}
}

func TestArchiveEncodingPatchValidation(t *testing.T) {
	s, _, _ := newArchiveServer(t)
	cases := []string{
		`{"fingerprint":"","encoding":"big5"}`,
		`{"fingerprint":"abc","encoding":"big5"}`,
		`{"fingerprint":"12:zz","encoding":"big5"}`,
	}
	for _, body := range cases {
		req := httptest.NewRequest(http.MethodPatch, "/api/archives/encoding", strings.NewReader(body))
		setGatewayHeaders(req, "1000", "alice", "false")
		if rec := serveT3(s, req); rec.Code != http.StatusBadRequest {
			t.Errorf("body %s status = %d", body, rec.Code)
		}
	}
	req := httptest.NewRequest(http.MethodPatch, "/api/archives/encoding",
		strings.NewReader(`{"fingerprint":"1:`+strings.Repeat("a", 64)+`","encoding":"latin1"}`))
	setGatewayHeaders(req, "1000", "alice", "false")
	if rec := serveT3(s, req); rec.Code != http.StatusBadRequest {
		t.Errorf("unsupported encoding status = %d", rec.Code)
	}
}

func TestArchiveEntriesBadEncodingQuery(t *testing.T) {
	s, _, archive := newArchiveServer(t)
	rec := archiveEntriesRequest(t, s, archive, "encoding=latin1")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestArchiveRoutesRequireIdentity(t *testing.T) {
	s, _, archive := newArchiveServer(t)
	req := httptest.NewRequest(http.MethodGet, "/api/archives/entries?path="+url.QueryEscape(archive), nil)
	if rec := serveT3(s, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("entries status = %d", rec.Code)
	}
	req = httptest.NewRequest(http.MethodPatch, "/api/archives/encoding", strings.NewReader("{}"))
	if rec := serveT3(s, req); rec.Code != http.StatusUnauthorized {
		t.Fatalf("patch status = %d", rec.Code)
	}
}

func previewRequest(t *testing.T, s *Server, archive, query string) *httptest.ResponseRecorder {
	t.Helper()
	p := "/api/archives/preview?path=" + url.QueryEscape(archive)
	if query != "" {
		p += "&" + query
	}
	req := httptest.NewRequest(http.MethodGet, p, nil)
	setGatewayHeaders(req, "1000", "alice", "false")
	return serveT3(s, req)
}

func TestArchivePreviewText(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	lister.extract = func(_ context.Context, req engine.ExtractRequest) error {
		return os.WriteFile(filepath.Join(req.Dest, req.Entries[0]), []byte("hello 预览"), 0o600)
	}
	rec := previewRequest(t, s, archive, "entryId=0")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	var out struct {
		Data archivePreviewData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Kind != "text" || out.Data.Content != "hello 预览" || out.Data.Name != "normal.txt" ||
		out.Data.Base64 || out.Data.Truncated {
		t.Fatalf("data = %+v", out.Data)
	}
	if len(lister.extractReq) != 1 || lister.extractReq[0].Archive != filepath.Clean(archive) ||
		lister.extractReq[0].Entries[0] != "normal.txt" {
		t.Fatalf("extract req = %+v", lister.extractReq)
	}
}

func TestArchivePreviewTruncates(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	lister.extract = func(_ context.Context, req engine.ExtractRequest) error {
		return os.WriteFile(filepath.Join(req.Dest, req.Entries[0]), []byte("abcdef"), 0o600)
	}
	rec := previewRequest(t, s, archive, "entryId=0&maxBytes=3")
	var out struct {
		Data archivePreviewData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Content != "abc" || !out.Data.Truncated {
		t.Fatalf("data = %+v", out.Data)
	}
}

func TestArchivePreviewImageIsBase64(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	lister.res.Entries = []engine.Entry{{Name: "pic.png", NameRaw: []byte("pic.png"), Size: 4}}
	lister.extract = func(_ context.Context, req engine.ExtractRequest) error {
		return os.WriteFile(filepath.Join(req.Dest, req.Entries[0]), []byte{0x89, 'P', 'N', 'G'}, 0o600)
	}
	rec := previewRequest(t, s, archive, "entryId=0")
	var out struct {
		Data archivePreviewData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Kind != "image" || !out.Data.Base64 || out.Data.MIME != "image/png" ||
		out.Data.Content != "iVBORw==" {
		t.Fatalf("data = %+v", out.Data)
	}
}

func TestArchivePreviewRejectsDirAndBadIndex(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	lister.res.Entries = []engine.Entry{{Name: "dir/", NameRaw: []byte("dir/"), IsDir: true}}
	if rec := previewRequest(t, s, archive, "entryId=0"); rec.Code != http.StatusBadRequest {
		t.Fatalf("dir status = %d", rec.Code)
	}
	if rec := previewRequest(t, s, archive, "entryId=9"); rec.Code != http.StatusBadRequest {
		t.Fatalf("index status = %d", rec.Code)
	}
	if rec := previewRequest(t, s, archive, "entryId=x"); rec.Code != http.StatusBadRequest {
		t.Fatalf("parse status = %d", rec.Code)
	}
}

func TestArchivePreviewPassesPassword(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	lister.res.Entries = []engine.Entry{{
		Name: "normal.txt", NameRaw: []byte("normal.txt"), Size: 1, Encrypted: true,
	}}
	lister.extract = func(_ context.Context, req engine.ExtractRequest) error {
		return os.WriteFile(filepath.Join(req.Dest, req.Entries[0]), []byte("x"), 0o600)
	}
	rec := previewRequest(t, s, archive, "entryId=0&password=pw")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
	if len(lister.reqs) != 1 || lister.reqs[0].Password != "pw" {
		t.Fatalf("list reqs = %+v", lister.reqs)
	}
	if len(lister.extractReq) != 1 || lister.extractReq[0].Password != "pw" || !lister.extractReq[0].Encrypted {
		t.Fatalf("extract reqs = %+v", lister.extractReq)
	}
}

func TestExtractedFileRejectsTraversal(t *testing.T) {
	root := t.TempDir()
	outsideDir := t.TempDir()
	outside := filepath.Join(outsideDir, "secret.txt")
	if err := os.WriteFile(outside, []byte("secret"), 0o600); err != nil {
		t.Fatal(err)
	}
	rel, err := filepath.Rel(root, outside)
	if err != nil {
		t.Fatal(err)
	}
	if got, err := extractedFile(root, filepath.ToSlash(rel)); err == nil {
		t.Fatalf("traversal escaped root: %s", got)
	}
	inside := filepath.Join(root, "inside.txt")
	if err := os.WriteFile(inside, []byte("ok"), 0o600); err != nil {
		t.Fatal(err)
	}
	got, err := extractedFile(root, "inside.txt")
	if err != nil || got != inside {
		t.Fatalf("inside = %q, %v", got, err)
	}
}

func TestArchivePreviewTruncationKeepsUTF8Prefix(t *testing.T) {
	s, lister, archive := newArchiveServer(t)
	lister.extract = func(_ context.Context, req engine.ExtractRequest) error {
		return os.WriteFile(filepath.Join(req.Dest, req.Entries[0]), []byte("中文"), 0o600)
	}
	rec := previewRequest(t, s, archive, "entryId=0&maxBytes=4")
	var out struct {
		Data archivePreviewData
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatal(err)
	}
	if out.Data.Content != "中" || !out.Data.Truncated {
		t.Fatalf("data = %+v", out.Data)
	}
}
