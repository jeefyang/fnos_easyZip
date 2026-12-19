package vault

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"easyzip/internal/store"
)

func newService(t *testing.T) (*Service, *store.Store, string) {
	t.Helper()
	root := t.TempDir()
	st, err := store.New(root)
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	return New(st), st, root
}

func mustCreate(t *testing.T, s *Service, uid, name, password string) Entry {
	t.Helper()
	e, err := s.Create(uid, Entry{Name: name, Password: password}, false)
	if err != nil {
		t.Fatalf("Create(%q): %v", name, err)
	}
	return e
}

func manyTags(n int) []string {
	out := make([]string, n)
	for i := range out {
		out[i] = "tag-" + strconv.Itoa(i)
	}
	return out
}

func TestCreateEncryptsAtRest(t *testing.T) {
	s, st, root := newService(t)
	uid := "1000"
	e := mustCreate(t, s, uid, "NAS", "s3cret")

	blob, found, err := st.Read(uid, store.FileVault)
	if err != nil || !found {
		t.Fatalf("read vault: found=%v err=%v", found, err)
	}
	if strings.Contains(string(blob), "s3cret") {
		t.Fatal("vault.json contains the plaintext password")
	}
	key, found, err := st.Read(uid, store.FileVaultKey)
	if err != nil || !found || len(key) != keySize {
		t.Fatalf("vault.key: found=%v len=%d err=%v", found, len(key), err)
	}

	entries, err := s.List(uid)
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(entries) != 1 || entries[0].ID != e.ID || entries[0].Password != "s3cret" {
		t.Fatalf("entries = %+v", entries)
	}
	if entries[0].CreatedAt == "" || entries[0].Source != SourceManual {
		t.Fatalf("entry metadata = %+v", entries[0])
	}

	if runtime.GOOS != "windows" {
		dir := filepath.Join(root, "users", uid)
		requireMode(t, filepath.Join(dir, string(store.FileVault)), 0o600)
		requireMode(t, filepath.Join(dir, string(store.FileVaultKey)), 0o600)
	}
}

func requireMode(t *testing.T, path string, want os.FileMode) {
	t.Helper()
	fi, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat %s: %v", path, err)
	}
	if got := fi.Mode().Perm(); got != want {
		t.Fatalf("%s mode = %o, want %o", path, got, want)
	}
}

func TestNameConflictAndOverwrite(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1001"
	first := mustCreate(t, s, uid, "NAS", "one")

	if _, err := s.Create(uid, Entry{Name: "NAS", Password: "two"}, false); !errors.Is(err, ErrNameExists) {
		t.Fatalf("duplicate error = %v, want ErrNameExists", err)
	}
	updated, err := s.Create(uid, Entry{Name: " NAS ", Password: "two", Tags: []string{" a ", "a", ""}, Note: "n"}, true)
	if err != nil {
		t.Fatalf("overwrite: %v", err)
	}
	if updated.ID != first.ID || updated.CreatedAt != first.CreatedAt {
		t.Fatalf("overwrite changed identity: %+v vs %+v", updated, first)
	}
	if updated.Password != "two" || updated.Note != "n" || len(updated.Tags) != 1 || updated.Tags[0] != "a" {
		t.Fatalf("overwritten entry = %+v", updated)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 1 {
		t.Fatalf("List after overwrite: %+v err=%v", entries, err)
	}
}

func TestTouchDeleteAndGet(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1002"
	e := mustCreate(t, s, uid, "NAS", "pw")

	at := time.Date(2026, 12, 8, 10, 0, 0, 0, time.UTC)
	if err := s.Touch(uid, e.ID, at); err != nil {
		t.Fatalf("Touch: %v", err)
	}
	got, ok, err := s.Get(uid, e.ID)
	if err != nil || !ok {
		t.Fatalf("Get: ok=%v err=%v", ok, err)
	}
	if got.LastUsedAt != at.Format(time.RFC3339) || got.UseCount != 1 {
		t.Fatalf("LastUsedAt = %q UseCount = %d", got.LastUsedAt, got.UseCount)
	}

	later := at.Add(time.Hour)
	if err := s.TouchPassword(uid, "pw", later); err != nil {
		t.Fatalf("TouchPassword: %v", err)
	}
	got, _, _ = s.Get(uid, e.ID)
	if got.LastUsedAt != later.Format(time.RFC3339) || got.UseCount != 2 {
		t.Fatalf("after TouchPassword: %+v", got)
	}
	if err := s.TouchPassword(uid, "not-in-vault", later); err != nil {
		t.Fatalf("TouchPassword unknown: %v", err)
	}

	recent, err := s.Recent(uid, 20)
	if err != nil || len(recent) != 1 || recent[0].ID != e.ID {
		t.Fatalf("Recent = %+v err=%v", recent, err)
	}

	if err := s.Delete(uid, e.ID); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := s.Delete(uid, e.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("second Delete = %v, want ErrNotFound", err)
	}
	if entries, err := s.List(uid); err != nil || len(entries) != 0 {
		t.Fatalf("List after delete: %+v err=%v", entries, err)
	}
	if err := s.Touch(uid, e.ID, at); err != nil {
		t.Fatalf("Touch missing entry: %v", err)
	}
	// 条目已删除后 Touch 不得改写或截断 vault.json。
	if entries, err := s.List(uid); err != nil || len(entries) != 0 {
		t.Fatalf("List after touch missing: %+v err=%v", entries, err)
	}
}

func TestEntryValidation(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1003"

	cases := []Entry{
		{Name: "  "},
		{Name: strings.Repeat("名", MaxNameRunes+1)},
		{Name: "ok", Password: strings.Repeat("x", MaxPasswordBytes+1)},
		{Name: "ok", Tags: manyTags(MaxTags + 1)},
	}
	for _, in := range cases {
		if _, err := s.Create(uid, in, false); err == nil {
			t.Fatalf("Create(%+v) should fail validation", in)
		} else {
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("Create(%+v) error = %T %v, want *ValidationError", in, err, err)
			}
		}
	}
}

func TestOverwritePreservesSource(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1009"
	if _, err := s.Import(uid, []byte(`[{"name":"a","password":"1"}]`), "json", false); err != nil {
		t.Fatalf("Import: %v", err)
	}
	updated, err := s.Create(uid, Entry{Name: "a", Password: "2"}, true)
	if err != nil {
		t.Fatalf("Create overwrite: %v", err)
	}
	if updated.Source != SourceImport {
		t.Fatalf("overwrite changed source to %q, want %q", updated.Source, SourceImport)
	}
}

func TestEntryLimit(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1004"
	for i := 0; i < MaxEntries; i++ {
		mustCreate(t, s, uid, "name-"+strconv.Itoa(i), "pw-"+strconv.Itoa(i))
	}
	if _, err := s.Create(uid, Entry{Name: "one-too-many", Password: "pw-final"}, false); !errors.Is(err, ErrTooManyEntries) {
		t.Fatalf("entry 501 error = %v, want ErrTooManyEntries", err)
	}
}

func TestMissingOrWrongKeyFailsClosed(t *testing.T) {
	s, st, root := newService(t)
	uid := "1005"
	mustCreate(t, s, uid, "NAS", "pw")

	dir := filepath.Join(root, "users", uid)
	if err := os.Remove(filepath.Join(dir, string(store.FileVaultKey))); err != nil {
		t.Fatalf("remove key: %v", err)
	}
	if _, err := s.List(uid); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("List without key = %v, want ErrMissingKey", err)
	}
	if _, err := s.Create(uid, Entry{Name: "other", Password: "pw"}, false); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("Create without key = %v, want ErrMissingKey", err)
	}

	if err := st.Write(uid, store.FileVaultKey, []byte("short")); err != nil {
		t.Fatalf("write short key: %v", err)
	}
	if _, err := s.List(uid); !errors.Is(err, ErrInvalidKey) {
		t.Fatalf("List with short key = %v, want ErrInvalidKey", err)
	}
}

func TestCorruptVaultFailsClosed(t *testing.T) {
	s, st, _ := newService(t)
	uid := "1006"
	mustCreate(t, s, uid, "NAS", "pw")

	if err := st.Write(uid, store.FileVault, []byte("{ not json")); err != nil {
		t.Fatalf("write corrupt vault: %v", err)
	}
	if _, err := s.List(uid); !errors.Is(err, ErrCorrupt) {
		t.Fatalf("List corrupt = %v, want ErrCorrupt", err)
	}

	if err := st.Write(uid, store.FileVault, []byte(`{"version":1,"nonce":"AAAA","data":"AAAA"}`)); err != nil {
		t.Fatalf("write bad ciphertext: %v", err)
	}
	if _, err := s.List(uid); !errors.Is(err, ErrDecrypt) {
		t.Fatalf("List bad ciphertext = %v, want ErrDecrypt", err)
	}
}

func TestConcurrentCreate(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1007"

	var wg sync.WaitGroup
	errs := make(chan error, 10)
	for i := 0; i < 10; i++ {
		wg.Add(1)
		go func(i int) {
			defer wg.Done()
			if _, err := s.Create(uid, Entry{Name: "name-" + strconv.Itoa(i), Password: "pw-" + strconv.Itoa(i)}, false); err != nil {
				errs <- err
			}
		}(i)
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatalf("concurrent Create: %v", err)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 10 {
		t.Fatalf("entries = %d err=%v, want 10", len(entries), err)
	}
}

func TestExportShape(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1008"
	mustCreate(t, s, uid, "NAS", "pw")
	exp, err := s.Export(uid)
	if err != nil {
		t.Fatalf("Export: %v", err)
	}
	if exp.Version != exportVersion || exp.ExportedAt == "" || len(exp.Entries) != 1 {
		t.Fatalf("export = %+v", exp)
	}
	if exp.Entries[0].UpdatedAt == "" || exp.Entries[0].Tags[0] != "default" {
		t.Fatalf("export entry fields = %+v", exp.Entries[0])
	}
	blob, err := json.Marshal(exp)
	if err != nil {
		t.Fatalf("marshal export: %v", err)
	}
	parsed, err := Parse(blob, "json")
	if err != nil || len(parsed) != 1 || parsed[0].Entry.Password != "pw" || parsed[0].Entry.Tags[0] != "default" {
		t.Fatalf("reparse export: %+v err=%v", parsed, err)
	}
}

func TestDuplicatePasswordRejected(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1101"
	mustCreate(t, s, uid, "a", "same-password")
	if _, err := s.Create(uid, Entry{Name: "b", Password: "same-password"}, false); !errors.Is(err, ErrPasswordExists) {
		t.Fatalf("duplicate password = %v, want ErrPasswordExists", err)
	}
}

func TestUnnamedEntriesGetSequentialNames(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1102"
	first, err := s.Create(uid, Entry{Password: "one"}, false)
	if err != nil {
		t.Fatal(err)
	}
	second, err := s.Create(uid, Entry{Password: "two"}, false)
	if err != nil {
		t.Fatal(err)
	}
	if first.Name != "密码" || second.Name != "密码 (2)" {
		t.Fatalf("auto names = %q, %q", first.Name, second.Name)
	}
	if len(first.Tags) != 1 || first.Tags[0] != "default" {
		t.Fatalf("default tags = %+v", first.Tags)
	}
}
