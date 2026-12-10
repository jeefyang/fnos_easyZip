package httpapi

import (
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"unicode/utf8"

	"easyzip/internal/authz"
	"easyzip/internal/job"
	"easyzip/internal/store"
)

// GBK 编码的「测试文件.txt」与「报告.doc」，用于补救入口夹具。
var remedyRawNames = []string{
	string([]byte{0xB2, 0xE2, 0xCA, 0xD4, 0xCE, 0xC4, 0xBC, 0xFE, '.', 't', 'x', 't'}),
	string([]byte{0xB1, 0xA8, 0xB8, 0xE6, '.', 'd', 'o', 'c'}),
}

func newRemedyServer(t *testing.T, uid int) (*Server, string) {
	t.Helper()
	s := newT3Server(t)
	s.Access = authz.New(s.Guard, &fakeACL{allow: true})
	st, err := store.New(s.DataDir)
	if err != nil {
		t.Fatal(err)
	}
	s.Jobs = job.NewManager(st, s.Access, nil, 1)
	root := s.Guard.Roots()[0]
	target := filepath.Join(root, "解压结果")
	if err := os.MkdirAll(target, 0o755); err != nil {
		t.Fatal(err)
	}
	for _, name := range remedyRawNames {
		if err := os.WriteFile(filepath.Join(target, name), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	shard := map[string]any{
		"version": 1,
		"jobs": []any{map[string]any{
			"id":        "j_00000000000000000000000001",
			"ownerUid":  uid,
			"kind":      "extract",
			"state":     "done",
			"name":      "测试包",
			"source":    []string{filepath.Join(root, "测试包.zip")},
			"dest":      target,
			"order":     1,
			"attempts":  1,
			"warnings":  []any{},
			"createdAt": "2026-12-10T00:00:00Z",
		}},
	}
	if err := st.WriteJSON("1000", store.FileJobs, shard); err != nil {
		t.Fatal(err)
	}
	return s, target
}

func remedyRequest(t *testing.T, method, path, body string) *http.Request {
	t.Helper()
	var req *http.Request
	if body == "" {
		req = httptest.NewRequest(method, path, nil)
	} else {
		req = httptest.NewRequest(method, path, strings.NewReader(body))
	}
	setGatewayHeaders(req, "1000", "alice", "false")
	return req
}

func TestEncodingRemedyPlanAndApply(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	s, target := newRemedyServer(t, 1000)
	const jobPath = "/api/jobs/j_00000000000000000000000001/encoding"

	rec := serveT3(s, remedyRequest(t, http.MethodGet, jobPath, ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["allowed"] != true || data["needsFix"] != true || data["encoding"] != "gb18030" {
		t.Fatalf("plan data = %+v", data)
	}
	if data["total"] != float64(2) || len(data["items"].([]any)) != 2 {
		t.Fatalf("plan items = %+v", data)
	}
	for _, name := range remedyRawNames {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Fatalf("dry-run 不应改名 %q: %v", name, err)
		}
	}

	rec = serveT3(s, remedyRequest(t, http.MethodPost, jobPath, `{"confirm":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("apply status = %d body=%s", rec.Code, rec.Body.String())
	}
	env = decodeT3(t, rec)
	data, _ = env.Data.(map[string]any)
	if data["applied"] != float64(2) || data["failed"] != float64(0) {
		t.Fatalf("apply data = %+v", data)
	}
	for _, name := range []string{"测试文件.txt", "报告.doc"} {
		if _, err := os.Stat(filepath.Join(target, name)); err != nil {
			t.Fatalf("应已改名 %q: %v", name, err)
		}
	}

	// 已修复的目录再次 dry-run：不允许，并提示不像乱码。
	rec = serveT3(s, remedyRequest(t, http.MethodGet, jobPath, ""))
	env = decodeT3(t, rec)
	data, _ = env.Data.(map[string]any)
	if data["allowed"] != false || data["total"] != float64(0) {
		t.Fatalf("clean plan data = %+v", data)
	}
	if msg, _ := data["message"].(string); !strings.Contains(msg, "不像乱码") {
		t.Fatalf("message = %q", msg)
	}
	rec = serveT3(s, remedyRequest(t, http.MethodPost, jobPath, `{"confirm":true}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("auto apply on clean dir status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEncodingRemedyRequiresConfirm(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	s, _ := newRemedyServer(t, 1000)
	rec := serveT3(s, remedyRequest(t, http.MethodPost,
		"/api/jobs/j_00000000000000000000000001/encoding", `{"encoding":"big5"}`))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEncodingRemedyOnlyOwner(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	s, _ := newRemedyServer(t, 1000)
	req := httptest.NewRequest(http.MethodGet, "/api/jobs/j_00000000000000000000000001/encoding", nil)
	setGatewayHeaders(req, "1001", "bob", "false")
	rec := serveT3(s, req)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d body=%s", rec.Code, rec.Body.String())
	}
}

func TestEncodingRemedyManualOverride(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows 文件名使用 UTF-16，无法表示非法 UTF-8 原始字节")
	}
	s, target := newRemedyServer(t, 1000)
	const jobPath = "/api/jobs/j_00000000000000000000000001/encoding"
	// 手动指定 cp437：跳过自动评分，强制按所选编码解码并执行。
	rec := serveT3(s, remedyRequest(t, http.MethodGet, jobPath+"?encoding=cp437", ""))
	if rec.Code != http.StatusOK {
		t.Fatalf("manual plan status = %d body=%s", rec.Code, rec.Body.String())
	}
	env := decodeT3(t, rec)
	data, _ := env.Data.(map[string]any)
	if data["manual"] != true || data["allowed"] != true || data["encoding"] != "cp437" {
		t.Fatalf("manual plan = %+v", data)
	}
	if data["total"] != float64(2) {
		t.Fatalf("manual total = %+v", data)
	}
	rec = serveT3(s, remedyRequest(t, http.MethodPost, jobPath, `{"encoding":"cp437","confirm":true}`))
	if rec.Code != http.StatusOK {
		t.Fatalf("manual apply status = %d body=%s", rec.Code, rec.Body.String())
	}
	env = decodeT3(t, rec)
	data, _ = env.Data.(map[string]any)
	if data["applied"] != float64(2) {
		t.Fatalf("manual apply = %+v", data)
	}
	got, err := os.ReadDir(target)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(remedyRawNames) {
		t.Fatalf("entries = %d", len(got))
	}
	for _, e := range got {
		name := e.Name()
		if name == remedyRawNames[0] || name == remedyRawNames[1] {
			t.Fatalf("manual fix did not rename %q", name)
		}
		if !utf8.ValidString(name) {
			t.Fatalf("renamed value is not valid UTF-8: %q", name)
		}
	}
}
