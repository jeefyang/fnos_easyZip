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

func mustCreate(t *testing.T, s *Service, uid, password string) Entry {
	t.Helper()
	e, err := s.Create(uid, Entry{Password: password})
	if err != nil {
		t.Fatalf("Create(%q): %v", password, err)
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
	e := mustCreate(t, s, uid, "s3cret")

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
	if !strings.Contains(e.ID, "-") {
		t.Fatalf("id = %q, want timestamp-random", e.ID)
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

func TestCreateAssignsUniqueIDsAndDefaults(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1001"
	first := mustCreate(t, s, uid, "one")
	second := mustCreate(t, s, uid, "two")
	if first.ID == "" || second.ID == "" || first.ID == second.ID {
		t.Fatalf("ids = %q, %q", first.ID, second.ID)
	}
	if len(first.Tags) != 1 || first.Tags[0] != "default" {
		t.Fatalf("default tags = %+v", first.Tags)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 2 {
		t.Fatalf("List = %+v err=%v", entries, err)
	}
}

func TestTouchDeleteAndGet(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1002"
	e := mustCreate(t, s, uid, "pw")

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
		{Password: strings.Repeat("x", MaxPasswordBytes+1)},
		{Password: "ok", Tags: manyTags(MaxTags + 1)},
		{Password: "ok", Tags: []string{strings.Repeat("标", MaxTagRunes+1)}},
	}
	for _, in := range cases {
		if _, err := s.Create(uid, in); err == nil {
			t.Fatalf("Create(%+v) should fail validation", in)
		} else {
			var ve *ValidationError
			if !errors.As(err, &ve) {
				t.Fatalf("Create(%+v) error = %T %v, want *ValidationError", in, err, err)
			}
		}
	}
}

func TestDeleteMany(t *testing.T) {
	s, _, _ := newService(t)
	uid := "2003"
	a := mustCreate(t, s, uid, "pw-a")
	b := mustCreate(t, s, uid, "pw-b")
	c := mustCreate(t, s, uid, "pw-c")

	deleted, err := s.DeleteMany(uid, []string{a.ID, c.ID, a.ID, "missing"})
	if err != nil || deleted != 2 {
		t.Fatalf("DeleteMany = %d err=%v, want 2", deleted, err)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 1 || entries[0].ID != b.ID {
		t.Fatalf("entries after DeleteMany = %+v err=%v", entries, err)
	}
	if deleted, err := s.DeleteMany(uid, []string{"missing"}); err != nil || deleted != 0 {
		t.Fatalf("DeleteMany unknown = %d err=%v", deleted, err)
	}
}

func TestSetCategory(t *testing.T) {
	s, _, _ := newService(t)
	uid := "2004"
	a := mustCreate(t, s, uid, "pw-a")
	b := mustCreate(t, s, uid, "pw-b")
	updated, err := s.SetCategory(uid, []string{a.ID, b.ID, "missing"}, "工作")
	if err != nil || updated != 2 {
		t.Fatalf("SetCategory = %d err=%v, want 2", updated, err)
	}
	entries, err := s.List(uid)
	if err != nil || entries[0].Tags[0] != "工作" || entries[1].Tags[0] != "工作" {
		t.Fatalf("entries after SetCategory = %+v err=%v", entries, err)
	}
}

func TestSamePasswordAllowedAcrossCategories(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1103"
	mustCreate(t, s, uid, "same-password")
	if _, err := s.Create(uid, Entry{Password: "same-password"}); !errors.Is(err, ErrPasswordExists) {
		t.Fatalf("duplicate password in default = %v, want ErrPasswordExists", err)
	}
	if _, err := s.Create(uid, Entry{Password: "same-password", Tags: []string{"工作"}}); err != nil {
		t.Fatalf("same password in another category: %v", err)
	}
	if _, err := s.Create(uid, Entry{Password: "same-password", Tags: []string{"工作"}}); !errors.Is(err, ErrPasswordExists) {
		t.Fatalf("duplicate password in same category = %v, want ErrPasswordExists", err)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v err=%v, want 2", entries, err)
	}
}

func TestSetCategoryRejectsDuplicatePasswordInTarget(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1104"
	first := mustCreate(t, s, uid, "dup")
	if _, err := s.Create(uid, Entry{Password: "dup", Tags: []string{"工作"}}); err != nil {
		t.Fatalf("create in work: %v", err)
	}
	if _, err := s.SetCategory(uid, []string{first.ID}, "工作"); !errors.Is(err, ErrPasswordExists) {
		t.Fatalf("SetCategory conflict = %v, want ErrPasswordExists", err)
	}
	entries, err := s.List(uid)
	if err != nil || entries[0].Tags[0] != "default" {
		t.Fatalf("conflicting move must not change entries: %+v err=%v", entries, err)
	}
}

func TestEntryLimit(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1004"
	for i := 0; i < MaxEntries; i++ {
		mustCreate(t, s, uid, "pw-"+strconv.Itoa(i))
	}
	if _, err := s.Create(uid, Entry{Password: "pw-final"}); !errors.Is(err, ErrTooManyEntries) {
		t.Fatalf("entry 501 error = %v, want ErrTooManyEntries", err)
	}
}

func TestMissingOrWrongKeyFailsClosed(t *testing.T) {
	s, st, root := newService(t)
	uid := "1005"
	mustCreate(t, s, uid, "pw")

	dir := filepath.Join(root, "users", uid)
	if err := os.Remove(filepath.Join(dir, string(store.FileVaultKey))); err != nil {
		t.Fatalf("remove key: %v", err)
	}
	if _, err := s.List(uid); !errors.Is(err, ErrMissingKey) {
		t.Fatalf("List without key = %v, want ErrMissingKey", err)
	}
	if _, err := s.Create(uid, Entry{Password: "other"}); !errors.Is(err, ErrMissingKey) {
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
	mustCreate(t, s, uid, "pw")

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
			if _, err := s.Create(uid, Entry{Password: "pw-" + strconv.Itoa(i)}); err != nil {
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
	seen := make(map[string]bool, len(entries))
	for _, e := range entries {
		if e.ID == "" || seen[e.ID] {
			t.Fatalf("duplicate or empty id: %+v", e)
		}
		seen[e.ID] = true
	}
}

func TestExportShape(t *testing.T) {
	s, _, _ := newService(t)
	uid := "1008"
	mustCreate(t, s, uid, "pw")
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
	if strings.Contains(string(blob), `"name"`) {
		t.Fatalf("export must not contain name: %s", blob)
	}
	parsed, err := Parse(blob, "json")
	if err != nil || len(parsed) != 1 || parsed[0].Entry.Password != "pw" || parsed[0].Entry.Tags[0] != "default" {
		t.Fatalf("reparse export: %+v err=%v", parsed, err)
	}
}
