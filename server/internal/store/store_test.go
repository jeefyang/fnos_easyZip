package store

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"reflect"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"
)

func newTestStore(t *testing.T) (*Store, string) {
	t.Helper()
	root := filepath.Join(t.TempDir(), "var")
	s, err := New(root)
	if err != nil {
		t.Fatalf("New(%q): %v", root, err)
	}
	return s, root
}

func mustUserDir(t *testing.T, s *Store, uid string) string {
	t.Helper()
	dir, err := s.UserDir(uid)
	if err != nil {
		t.Fatalf("UserDir(%q): %v", uid, err)
	}
	return dir
}

func jsonBytes(t *testing.T, v any) []byte {
	t.Helper()
	b, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal fixture: %v", err)
	}
	return b
}

func requirePerm(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	if runtime.GOOS == "windows" {
		return
	}
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Fatalf("mode of %s = %04o, want %04o", path, got, want)
	}
}

func firstErr(ch <-chan error) error {
	var first error
	for err := range ch {
		if first == nil {
			first = err
		}
	}
	return first
}

func TestNewCreatesPrivateLayout(t *testing.T) {
	s, root := newTestStore(t)
	users := filepath.Join(root, "users")
	requirePerm(t, root, dirMode)
	requirePerm(t, users, dirMode)

	dir := mustUserDir(t, s, "1000")
	requirePerm(t, dir, dirMode)

	if _, err := New(""); err == nil {
		t.Fatal("New with empty root should fail")
	}
}

func TestNewRejectsRootSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs Unix privileges")
	}
	parent := t.TempDir()
	target := filepath.Join(parent, "target")
	if err := os.Mkdir(target, 0o755); err != nil {
		t.Fatalf("mkdir target: %v", err)
	}
	requirePerm(t, target, 0o755)
	link := filepath.Join(parent, "var")
	if err := os.Symlink(target, link); err != nil {
		t.Fatalf("symlink root: %v", err)
	}
	if _, err := New(link); err == nil {
		t.Fatal("New should reject a symlinked root")
	}
	requirePerm(t, target, 0o755)
}

func prefsEqual(a, b Prefs) bool { return reflect.DeepEqual(a, b) }

func TestPrefsDefaultsAndRoundTrip(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "1000"

	got, err := s.LoadPrefs(uid)
	if err != nil {
		t.Fatalf("LoadPrefs: %v", err)
	}
	if !prefsEqual(got, DefaultPrefs()) {
		t.Fatalf("default prefs = %+v, want %+v", got, DefaultPrefs())
	}

	want := Prefs{
		SmartExtract:       false,
		DeleteAfter:        true,
		TryVault:           false,
		TryVaultCategories: []string{},
		Theme:              ThemeDark,
		DefaultDir:         "/data/downloads",
		Encoding:           "gbk",
	}
	if err := s.SavePrefs(uid, want); err != nil {
		t.Fatalf("SavePrefs: %v", err)
	}
	got, err = s.LoadPrefs(uid)
	if err != nil {
		t.Fatalf("LoadPrefs after save: %v", err)
	}
	if !prefsEqual(got, want) {
		t.Fatalf("prefs = %+v, want %+v", got, want)
	}

	got, err = s.UpdatePrefs(uid, func(p *Prefs) error {
		p.Theme = ThemeLight
		p.DeleteAfter = false
		return nil
	})
	if err != nil {
		t.Fatalf("UpdatePrefs: %v", err)
	}
	if got.Theme != ThemeLight || got.DeleteAfter || got.SmartExtract != want.SmartExtract {
		t.Fatalf("updated prefs = %+v", got)
	}

	dir := mustUserDir(t, s, uid)
	requirePerm(t, dir, dirMode)
	requirePerm(t, filepath.Join(dir, string(FilePrefs)), fileMode)
	requirePerm(t, filepath.Join(dir, lockName), fileMode)
}

func TestPrefsPartialDocument(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "1001"

	if err := s.Write(uid, FilePrefs, jsonBytes(t, map[string]any{
		"theme":        ThemeDark,
		"smartExtract": false,
	})); err != nil {
		t.Fatalf("write partial prefs: %v", err)
	}
	got, err := s.LoadPrefs(uid)
	if err != nil {
		t.Fatalf("LoadPrefs: %v", err)
	}
	want := Prefs{SmartExtract: false, DeleteAfter: false, TryVault: true, TryVaultCategories: []string{}, Theme: ThemeDark, DefaultDir: "", Encoding: EncodingAuto}
	if !prefsEqual(got, want) {
		t.Fatalf("partial prefs = %+v, want %+v", got, want)
	}

	if err := s.Write(uid, FilePrefs, jsonBytes(t, map[string]any{"theme": "", "encoding": ""})); err != nil {
		t.Fatalf("write empty prefs: %v", err)
	}
	got, err = s.LoadPrefs(uid)
	if err != nil {
		t.Fatalf("LoadPrefs: %v", err)
	}
	if got.Theme != ThemeLight || got.Encoding != EncodingAuto || !got.SmartExtract {
		t.Fatalf("normalized prefs = %+v", got)
	}
}

func TestPrefsCorruptionRecovery(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "1002"
	dir := mustUserDir(t, s, uid)

	if err := os.WriteFile(filepath.Join(dir, string(FilePrefs)), []byte("{ not json"), 0o600); err != nil {
		t.Fatalf("write corrupt prefs: %v", err)
	}
	got, err := s.LoadPrefs(uid)
	if err != nil {
		t.Fatalf("LoadPrefs on corrupt file: %v", err)
	}
	if !prefsEqual(got, DefaultPrefs()) {
		t.Fatalf("recovered prefs = %+v, want defaults", got)
	}

	backups, err := filepath.Glob(filepath.Join(dir, "prefs.json.bad-*"))
	if err != nil {
		t.Fatalf("glob backups: %v", err)
	}
	if len(backups) != 1 {
		t.Fatalf("got %d backups, want 1", len(backups))
	}
	raw, err := os.ReadFile(backups[0])
	if err != nil {
		t.Fatalf("read backup: %v", err)
	}
	if string(raw) != "{ not json" {
		t.Fatalf("backup content = %q", raw)
	}
	requirePerm(t, backups[0], fileMode)

	data, found, err := s.Read(uid, FilePrefs)
	if err != nil || !found {
		t.Fatalf("Read rebuilt prefs: found=%v err=%v", found, err)
	}
	var decoded Prefs
	if err := json.Unmarshal(data, &decoded); err != nil {
		t.Fatalf("rebuilt prefs is not JSON: %v", err)
	}
	if !prefsEqual(decoded, DefaultPrefs()) {
		t.Fatalf("rebuilt prefs = %+v", decoded)
	}
}

func TestPrefsNullIsQuarantined(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "1004"
	dir := mustUserDir(t, s, uid)

	if err := os.WriteFile(filepath.Join(dir, string(FilePrefs)), []byte("null"), 0o600); err != nil {
		t.Fatalf("write null prefs: %v", err)
	}
	got, err := s.LoadPrefs(uid)
	if err != nil {
		t.Fatalf("LoadPrefs on null: %v", err)
	}
	if !prefsEqual(got, DefaultPrefs()) {
		t.Fatalf("prefs after null = %+v, want defaults", got)
	}
	backups, err := filepath.Glob(filepath.Join(dir, "prefs.json.bad-*"))
	if err != nil {
		t.Fatalf("glob backups: %v", err)
	}
	if len(backups) != 1 {
		t.Fatalf("got %d backups, want 1", len(backups))
	}
}

func TestReadJSONCorruptionPreserved(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "1003"
	dir := mustUserDir(t, s, uid)
	bad := []byte("{ not json")
	if err := os.WriteFile(filepath.Join(dir, string(FileVault)), bad, 0o600); err != nil {
		t.Fatalf("write corrupt vault: %v", err)
	}

	var dst map[string]any
	found, err := s.ReadJSON(uid, FileVault, &dst)
	if !found {
		t.Fatal("ReadJSON should report found=true for a corrupt file")
	}
	var ce *CorruptError
	if !errors.As(err, &ce) {
		t.Fatalf("ReadJSON error = %v, want *CorruptError", err)
	}
	if ce.File != FileVault {
		t.Fatalf("CorruptError.File = %q", ce.File)
	}

	data, _, err := s.Read(uid, FileVault)
	if err != nil {
		t.Fatalf("Read corrupt vault: %v", err)
	}
	if string(data) != string(bad) {
		t.Fatalf("generic ReadJSON modified the file: %q", data)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "vault.json.bad-*"))
	if len(backups) != 0 {
		t.Fatalf("generic ReadJSON quarantined %d files", len(backups))
	}
}

func TestArchiveMetaSingleFileAndRoundTrip(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "2000"
	fp := "1024:abcdef"
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	m, err := s.LoadArchiveMeta(uid)
	if err != nil {
		t.Fatalf("LoadArchiveMeta: %v", err)
	}
	if m.Version != archiveMetaVersion || len(m.Encoding) != 0 || len(m.Passwords) != 0 {
		t.Fatalf("empty archive-meta = %+v", m)
	}

	if err := s.SetEncoding(uid, fp, "gbk"); err != nil {
		t.Fatalf("SetEncoding: %v", err)
	}
	if err := s.BindPassword(uid, fp, "entry-1", t0); err != nil {
		t.Fatalf("BindPassword: %v", err)
	}

	m, err = s.LoadArchiveMeta(uid)
	if err != nil {
		t.Fatalf("LoadArchiveMeta: %v", err)
	}
	if enc, ok := m.LookupEncoding(fp); !ok || enc != "gbk" {
		t.Fatalf("encoding lookup = %q, %v", enc, ok)
	}
	b, ok := m.LookupPassword(fp)
	if !ok || b.EntryID != "entry-1" || !b.LastHitAt.Equal(t0) {
		t.Fatalf("password binding = %+v, %v", b, ok)
	}

	t1 := t0.Add(time.Hour)
	if err := s.TouchPassword(uid, fp, t1); err != nil {
		t.Fatalf("TouchPassword: %v", err)
	}
	m, _ = s.LoadArchiveMeta(uid)
	b, _ = m.LookupPassword(fp)
	if !b.LastHitAt.Equal(t1) {
		t.Fatalf("lastHitAt = %v, want %v", b.LastHitAt, t1)
	}

	if err := s.SetEncoding(uid, fp, ""); err != nil {
		t.Fatalf("clear encoding: %v", err)
	}
	m, _ = s.LoadArchiveMeta(uid)
	if _, ok := m.LookupEncoding(fp); ok {
		t.Fatal("empty encoding should delete the entry")
	}

	if err := s.SetEncoding(uid, "", "gbk"); err == nil {
		t.Fatal("SetEncoding with empty fingerprint should fail")
	}
	if err := s.BindPassword(uid, "", "entry-1", t0); err == nil {
		t.Fatal("BindPassword with empty fingerprint should fail")
	}
	if err := s.BindPassword(uid, fp, "", t0); err == nil {
		t.Fatal("BindPassword with empty entry id should fail")
	}
	if err := s.TouchPassword(uid, "", t0); err == nil {
		t.Fatal("TouchPassword with empty fingerprint should fail")
	}

	dir := mustUserDir(t, s, uid)
	data, found, err := s.Read(uid, FileArchiveMeta)
	if err != nil || !found {
		t.Fatalf("Read archive-meta: found=%v err=%v", found, err)
	}
	var raw struct {
		Version   int
		Encoding  map[string]string
		Passwords map[string]PasswordBinding
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		t.Fatalf("archive-meta is not JSON: %v", err)
	}
	if raw.Version != 1 || raw.Encoding == nil || raw.Passwords == nil {
		t.Fatalf("archive-meta shape = %+v", raw)
	}
	if len(raw.Passwords) != 1 || raw.Passwords[fp].EntryID != "entry-1" {
		t.Fatalf("passwords = %+v", raw.Passwords)
	}
	if len(raw.Encoding) != 0 {
		t.Fatalf("cleared encoding still present: %+v", raw.Encoding)
	}

	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read user dir: %v", err)
	}
	for _, e := range entries {
		switch e.Name() {
		case string(FileArchiveMeta), lockName:
		default:
			t.Fatalf("unexpected per-user file %q; archive memory must stay in one file", e.Name())
		}
	}
}

func TestArchiveMetaCorruptionRecovery(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "2001"
	dir := mustUserDir(t, s, uid)
	if err := os.WriteFile(filepath.Join(dir, string(FileArchiveMeta)), []byte("{ not json"), 0o600); err != nil {
		t.Fatalf("write corrupt archive-meta: %v", err)
	}

	m, err := s.LoadArchiveMeta(uid)
	if err != nil {
		t.Fatalf("LoadArchiveMeta on corrupt file: %v", err)
	}
	if m.Version != archiveMetaVersion || len(m.Encoding) != 0 || len(m.Passwords) != 0 {
		t.Fatalf("recovered archive-meta = %+v", m)
	}
	backups, _ := filepath.Glob(filepath.Join(dir, "archive-meta.json.bad-*"))
	if len(backups) != 1 {
		t.Fatalf("got %d backups, want 1", len(backups))
	}
	data, found, err := s.Read(uid, FileArchiveMeta)
	if err != nil || !found || !json.Valid(data) {
		t.Fatalf("rebuilt archive-meta: found=%v err=%v valid=%v", found, err, json.Valid(data))
	}
}

func TestArchiveMetaVersion(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "2002"

	if err := s.Write(uid, FileArchiveMeta, jsonBytes(t, map[string]any{
		"version":  0,
		"encoding": map[string]string{"fp": "gbk"},
	})); err != nil {
		t.Fatalf("write v0 archive-meta: %v", err)
	}
	m, err := s.LoadArchiveMeta(uid)
	if err != nil {
		t.Fatalf("LoadArchiveMeta v0: %v", err)
	}
	if m.Version != archiveMetaVersion {
		t.Fatalf("v0 normalized to %d", m.Version)
	}
	if enc, ok := m.LookupEncoding("fp"); !ok || enc != "gbk" {
		t.Fatalf("v0 encoding lost: %q %v", enc, ok)
	}

	if err := s.Write(uid, FileArchiveMeta, jsonBytes(t, map[string]any{"version": 2})); err != nil {
		t.Fatalf("write v2 archive-meta: %v", err)
	}
	if _, err := s.LoadArchiveMeta(uid); err == nil {
		t.Fatal("LoadArchiveMeta should reject an unknown version")
	}
	data, _, _ := s.Read(uid, FileArchiveMeta)
	if !strings.Contains(string(data), "\"version\":2") {
		t.Fatalf("unsupported version was modified: %s", data)
	}
}

func TestArchiveMetaConcurrentWriters(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "2003"
	const workers = 8
	t0 := time.Date(2026, 12, 8, 12, 0, 0, 0, time.UTC)

	var wg sync.WaitGroup
	errs := make(chan error, workers*2)
	for i := 0; i < workers; i++ {
		wg.Add(2)
		go func(i int) {
			defer wg.Done()
			fp := fmt.Sprintf("fp-%d", i)
			for j := 0; j < 10; j++ {
				if err := s.SetEncoding(uid, fp, "gbk"); err != nil {
					errs <- err
					return
				}
			}
		}(i)
		go func(i int) {
			defer wg.Done()
			fp := fmt.Sprintf("fp-%d", i)
			for j := 0; j < 10; j++ {
				if err := s.BindPassword(uid, fp, fmt.Sprintf("entry-%d", i), t0); err != nil {
					errs <- err
					return
				}
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	if err := firstErr(errs); err != nil {
		t.Fatalf("concurrent archive update: %v", err)
	}

	m, err := s.LoadArchiveMeta(uid)
	if err != nil {
		t.Fatalf("LoadArchiveMeta: %v", err)
	}
	if len(m.Encoding) != workers || len(m.Passwords) != workers {
		t.Fatalf("merged document has %d encodings, %d passwords; want %d each", len(m.Encoding), len(m.Passwords), workers)
	}
	for i := 0; i < workers; i++ {
		fp := fmt.Sprintf("fp-%d", i)
		if enc, ok := m.LookupEncoding(fp); !ok || enc != "gbk" {
			t.Fatalf("encoding %q = %q, %v", fp, enc, ok)
		}
		if b, ok := m.LookupPassword(fp); !ok || b.EntryID != fmt.Sprintf("entry-%d", i) {
			t.Fatalf("password %q = %+v, %v", fp, b, ok)
		}
	}
}

func TestAtomicWriteAndNoTempFiles(t *testing.T) {
	s, _ := newTestStore(t)
	dir := mustUserDir(t, s, "3000")
	path := filepath.Join(dir, "atomic.json")

	if err := atomicWrite(path, []byte("{\"ok\":true}")); err != nil {
		t.Fatalf("atomicWrite: %v", err)
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read atomic file: %v", err)
	}
	if string(data) != "{\"ok\":true}" {
		t.Fatalf("atomic content = %q", data)
	}
	requirePerm(t, path, fileMode)

	large := "{\"ok\":false,\"pad\":\"" + strings.Repeat("x", 1<<16) + "\"}"
	if err := atomicWrite(path, []byte(large)); err != nil {
		t.Fatalf("atomicWrite replace: %v", err)
	}
	data, err = os.ReadFile(path)
	if err != nil {
		t.Fatalf("read replaced file: %v", err)
	}
	if string(data) != large {
		t.Fatalf("replacement length = %d, want %d", len(data), len(large))
	}
	matches, _ := filepath.Glob(filepath.Join(dir, ".atomic.json.tmp-*"))
	if len(matches) != 0 {
		t.Fatalf("temporary files left behind: %v", matches)
	}
}

func TestConcurrentUpdateJSON(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "3001"
	type counter struct {
		N int
	}
	const workers = 8
	const iterations = 25

	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for i := 0; i < workers; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for j := 0; j < iterations; j++ {
				var c counter
				if err := s.UpdateJSON(uid, FileJobs, &c, func() error {
					c.N++
					return nil
				}); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	if err := firstErr(errs); err != nil {
		t.Fatalf("concurrent UpdateJSON: %v", err)
	}

	var final counter
	found, err := s.ReadJSON(uid, FileJobs, &final)
	if err != nil || !found {
		t.Fatalf("ReadJSON jobs: found=%v err=%v", found, err)
	}
	if final.N != workers*iterations {
		t.Fatalf("final counter = %d, want %d", final.N, workers*iterations)
	}
}

func TestUpdateJSONRollbackAndCorruption(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "3002"
	type counter struct {
		N int
	}

	if err := s.WriteJSON(uid, FileJobs, &counter{N: 5}); err != nil {
		t.Fatalf("WriteJSON: %v", err)
	}
	boom := errors.New("boom")
	if err := s.UpdateJSON(uid, FileJobs, &counter{}, func() error { return boom }); !errors.Is(err, boom) {
		t.Fatalf("UpdateJSON callback error = %v, want boom", err)
	}
	var got counter
	if _, err := s.ReadJSON(uid, FileJobs, &got); err != nil || got.N != 5 {
		t.Fatalf("callback error changed file: %+v err=%v", got, err)
	}

	if err := s.Write(uid, FileJobs, []byte("{ not json")); err != nil {
		t.Fatalf("write corrupt jobs: %v", err)
	}
	var dst counter
	err := s.UpdateJSON(uid, FileJobs, &dst, func() error { return nil })
	var ce *CorruptError
	if !errors.As(err, &ce) {
		t.Fatalf("UpdateJSON corrupt error = %v, want *CorruptError", err)
	}
}

func TestInvalidUIDAndFile(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "4000"

	invalidUIDs := []string{"", "../1000", "1000/2", "1000\\2", "1000\n", " 1000", "+1000", "-1", "12345678901", "１000", "one"}
	for _, invalid := range invalidUIDs {
		if _, err := s.UserDir(invalid); !errors.Is(err, ErrInvalidUID) {
			t.Fatalf("UserDir(%q) error = %v, want ErrInvalidUID", invalid, err)
		}
		if err := s.Write(invalid, FilePrefs, []byte("{}")); !errors.Is(err, ErrInvalidUID) {
			t.Fatalf("Write(%q) error = %v, want ErrInvalidUID", invalid, err)
		}
	}

	invalidFiles := []File{"", "../prefs.json", "prefs.json/../vault.json", "other.json", "prefs.json.bad-20261208", "PREFs.json"}
	for _, f := range invalidFiles {
		if _, _, err := s.Read(uid, f); !errors.Is(err, ErrInvalidFile) {
			t.Fatalf("Read(%q) error = %v, want ErrInvalidFile", f, err)
		}
		if err := s.Write(uid, f, []byte("{}")); !errors.Is(err, ErrInvalidFile) {
			t.Fatalf("Write(%q) error = %v, want ErrInvalidFile", f, err)
		}
		var dst map[string]any
		if _, err := s.ReadJSON(uid, f, &dst); !errors.Is(err, ErrInvalidFile) {
			t.Fatalf("ReadJSON(%q) error = %v, want ErrInvalidFile", f, err)
		}
		if err := s.WriteJSON(uid, f, &dst); !errors.Is(err, ErrInvalidFile) {
			t.Fatalf("WriteJSON(%q) error = %v, want ErrInvalidFile", f, err)
		}
		if err := s.UpdateJSON(uid, f, &dst, func() error { return nil }); !errors.Is(err, ErrInvalidFile) {
			t.Fatalf("UpdateJSON(%q) error = %v, want ErrInvalidFile", f, err)
		}
	}

	if err := s.UpdateJSON("../4000", FileJobs, &map[string]any{}, func() error { return nil }); !errors.Is(err, ErrInvalidUID) {
		t.Fatalf("UpdateJSON invalid uid error = %v, want ErrInvalidUID", err)
	}
}

func TestMissingFiles(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "4001"

	if _, found, err := s.Read(uid, FileVault); err != nil || found {
		t.Fatalf("Read missing: found=%v err=%v", found, err)
	}
	var dst map[string]any
	if found, err := s.ReadJSON(uid, FileVault, &dst); err != nil || found {
		t.Fatalf("ReadJSON missing: found=%v err=%v", found, err)
	}
	p, err := s.LoadPrefs(uid)
	if err != nil || !prefsEqual(p, DefaultPrefs()) {
		t.Fatalf("LoadPrefs missing: %+v err=%v", p, err)
	}
	m, err := s.LoadArchiveMeta(uid)
	if err != nil || m.Version != archiveMetaVersion {
		t.Fatalf("LoadArchiveMeta missing: %+v err=%v", m, err)
	}
}

func TestConcurrentReadersSeeCompleteJSON(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows may refuse to replace a file while a reader has it open")
	}
	s, _ := newTestStore(t)
	uid := "3003"
	type doc struct {
		N   int
		Pad string
	}
	if err := s.WriteJSON(uid, FileJobs, &doc{N: 0, Pad: strings.Repeat("x", 1<<15)}); err != nil {
		t.Fatalf("initial WriteJSON: %v", err)
	}

	stop := make(chan struct{})
	errs := make(chan error, 1)
	var wg sync.WaitGroup
	report := func(err error) {
		select {
		case errs <- err:
		default:
		}
	}
	for i := 0; i < 4; i++ {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for {
				select {
				case <-stop:
					return
				default:
				}
				data, found, err := s.Read(uid, FileJobs)
				if err != nil {
					report(err)
					return
				}
				if !found {
					report(errors.New("jobs file disappeared during rename"))
					return
				}
				if !json.Valid(data) {
					report(fmt.Errorf("reader saw partial JSON: %q", data))
					return
				}
			}
		}()
	}

	for i := 1; i <= 50; i++ {
		if err := s.WriteJSON(uid, FileJobs, &doc{N: i, Pad: strings.Repeat("x", 1<<15+i)}); err != nil {
			report(err)
			break
		}
	}
	close(stop)
	wg.Wait()
	close(errs)
	if err := firstErr(errs); err != nil {
		t.Fatalf("concurrent reader/writer: %v", err)
	}
}

func TestSymlinkRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	s, _ := newTestStore(t)
	uid := "5000"
	outside := t.TempDir()
	if err := os.Symlink(outside, filepath.Join(filepath.Join(s.Root(), "users"), uid)); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, err := s.UserDir(uid); err == nil {
		t.Fatal("UserDir should reject a symlinked user directory")
	}
	if _, _, err := s.Read(uid, FilePrefs); err == nil {
		t.Fatal("Read should reject a symlinked user directory")
	}
}

func TestUsersDirSymlinkRejected(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	root := filepath.Join(t.TempDir(), "var")
	if err := os.MkdirAll(root, 0o755); err != nil {
		t.Fatalf("mkdir root: %v", err)
	}
	outside := t.TempDir()
	if err := os.Chmod(outside, 0o755); err != nil {
		t.Fatalf("chmod outside: %v", err)
	}
	before, err := os.Stat(outside)
	if err != nil {
		t.Fatalf("stat outside: %v", err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "users")); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, err := New(root); err == nil {
		t.Fatal("New should reject a symlinked users directory")
	}
	after, err := os.Stat(outside)
	if err != nil {
		t.Fatalf("stat outside after New: %v", err)
	}
	if before.Mode() != after.Mode() {
		t.Fatalf("New followed users symlink and chmodded target: %v -> %v", before.Mode(), after.Mode())
	}
}

func TestReadRejectsSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	s, _ := newTestStore(t)
	uid := "5001"
	dir := mustUserDir(t, s, uid)
	victim := filepath.Join(t.TempDir(), "secret")
	if err := os.WriteFile(victim, []byte("secret"), 0o600); err != nil {
		t.Fatalf("write victim: %v", err)
	}
	if err := os.Symlink(victim, filepath.Join(dir, string(FilePrefs))); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if _, _, err := s.Read(uid, FilePrefs); err == nil {
		t.Fatal("Read should not follow a symlink")
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "secret" {
		t.Fatalf("victim changed: %q err=%v", data, err)
	}
}

func TestAtomicWriteReplacesSymlink(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("symlink creation needs privileges on Windows")
	}
	s, _ := newTestStore(t)
	dir := mustUserDir(t, s, "5002")
	victim := filepath.Join(t.TempDir(), "victim")
	if err := os.WriteFile(victim, []byte("old"), 0o600); err != nil {
		t.Fatalf("write victim: %v", err)
	}
	path := filepath.Join(dir, "atomic.json")
	if err := os.Symlink(victim, path); err != nil {
		t.Skipf("cannot create symlink: %v", err)
	}
	if err := atomicWrite(path, []byte("new")); err != nil {
		t.Fatalf("atomicWrite over symlink: %v", err)
	}
	data, err := os.ReadFile(victim)
	if err != nil || string(data) != "old" {
		t.Fatalf("atomicWrite followed symlink: %q err=%v", data, err)
	}
	fi, err := os.Lstat(path)
	if err != nil {
		t.Fatalf("lstat path: %v", err)
	}
	if fi.Mode()&os.ModeSymlink != 0 {
		t.Fatal("target should be a regular file after rename")
	}
	data, _ = os.ReadFile(path)
	if string(data) != "new" {
		t.Fatalf("new file content = %q", data)
	}
}

func TestRepairModes(t *testing.T) {
	if runtime.GOOS == "windows" {
		t.Skip("Windows does not expose Unix permission bits")
	}
	root := filepath.Join(t.TempDir(), "var")
	users := filepath.Join(root, "users")
	uidDir := filepath.Join(users, "6000")
	if err := os.MkdirAll(uidDir, 0o755); err != nil {
		t.Fatalf("mkdir fixture: %v", err)
	}
	if err := os.WriteFile(filepath.Join(uidDir, string(FilePrefs)), []byte("{}"), 0o644); err != nil {
		t.Fatalf("write fixture prefs: %v", err)
	}
	s, err := New(root)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	requirePerm(t, users, dirMode)
	requirePerm(t, uidDir, dirMode)
	requirePerm(t, filepath.Join(uidDir, string(FilePrefs)), fileMode)

	if err := os.Chmod(uidDir, 0o755); err != nil {
		t.Fatalf("chmod uid dir: %v", err)
	}
	if err := os.Chmod(filepath.Join(uidDir, string(FilePrefs)), 0o644); err != nil {
		t.Fatalf("chmod prefs: %v", err)
	}
	if err := s.Repair(); err != nil {
		t.Fatalf("Repair: %v", err)
	}
	requirePerm(t, uidDir, dirMode)
	requirePerm(t, filepath.Join(uidDir, string(FilePrefs)), fileMode)
}

func TestUpdateFileRawReadModifyWrite(t *testing.T) {
	s, _ := newTestStore(t)
	uid := "6001"

	if err := s.UpdateFile(uid, FileVault, func(old []byte, found bool) ([]byte, error) {
		if found || len(old) != 0 {
			t.Fatalf("first update: found=%v old=%q", found, old)
		}
		return []byte("first"), nil
	}); err != nil {
		t.Fatalf("first UpdateFile: %v", err)
	}
	if err := s.UpdateFile(uid, FileVault, func(old []byte, found bool) ([]byte, error) {
		if !found || string(old) != "first" {
			t.Fatalf("second update: found=%v old=%q", found, old)
		}
		return []byte("second"), nil
	}); err != nil {
		t.Fatalf("second UpdateFile: %v", err)
	}
	data, found, err := s.Read(uid, FileVault)
	if err != nil || !found || string(data) != "second" {
		t.Fatalf("Read after updates: found=%v data=%q err=%v", found, data, err)
	}

	boom := errors.New("boom")
	if err := s.UpdateFile(uid, FileVault, func([]byte, bool) ([]byte, error) {
		return nil, boom
	}); !errors.Is(err, boom) {
		t.Fatalf("callback error = %v, want boom", err)
	}
	data, _, err = s.Read(uid, FileVault)
	if err != nil || string(data) != "second" {
		t.Fatalf("file changed after failed update: %q err=%v", data, err)
	}

	if err := s.UpdateFile(uid, File("../vault.json"), func([]byte, bool) ([]byte, error) {
		return nil, nil
	}); !errors.Is(err, ErrInvalidFile) {
		t.Fatalf("invalid file error = %v, want ErrInvalidFile", err)
	}
	if err := s.UpdateFile(uid, FileVault, nil); err == nil {
		t.Fatal("nil update function must fail")
	}
}

func TestEncodingLookup(t *testing.T) {
	s, err := New(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	if _, ok, err := s.Encoding("1000", "5:abc"); err != nil || ok {
		t.Fatalf("empty lookup = %v,%v", ok, err)
	}
	if err := s.SetEncoding("1000", "5:abc", "gb18030"); err != nil {
		t.Fatal(err)
	}
	enc, ok, err := s.Encoding("1000", "5:abc")
	if err != nil || !ok || enc != "gb18030" {
		t.Fatalf("lookup = %q,%v,%v", enc, ok, err)
	}
	if err := s.SetEncoding("2000", "5:abc", ""); err != nil {
		t.Fatal(err)
	}
}
