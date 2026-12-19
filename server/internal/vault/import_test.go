package vault

import (
	"errors"
	"strings"
	"testing"
)

func TestParseJSONArrayAndWrapper(t *testing.T) {
	array := []byte(`[{"name":"a","password":"1","tags":["x"],"note":"n"}]`)
	parsed, err := Parse(array, "json")
	if err != nil || len(parsed) != 1 {
		t.Fatalf("array parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Name != "a" || parsed[0].Entry.Password != "1" || len(parsed[0].Entry.Tags) != 1 {
		t.Fatalf("array entry = %+v", parsed[0].Entry)
	}

	wrapped := []byte(`{"version":1,"entries":[{"name":"b","password":"2"}]}`)
	parsed, err = Parse(wrapped, "json")
	if err != nil || len(parsed) != 1 || parsed[0].Entry.Name != "b" {
		t.Fatalf("wrapper parse: %+v err=%v", parsed, err)
	}

	var pe *ParseError
	if _, err := Parse([]byte("{ not json"), "json"); !errors.As(err, &pe) {
		t.Fatalf("bad JSON error = %v, want ParseError", err)
	}
	if _, err := Parse(nil, "json"); !errors.As(err, &pe) {
		t.Fatalf("empty JSON error = %v, want ParseError", err)
	}
}

func TestParseJSONSimpleTemplates(t *testing.T) {
	parsed, err := Parse([]byte(`["pw1", "", "pw2"]`), "json")
	if err != nil || len(parsed) != 3 {
		t.Fatalf("string array parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Password != "pw1" || parsed[1].Entry.Password != "" || len(parsed[1].Entry.Tags) != 0 {
		t.Fatalf("string array entries = %+v", parsed)
	}

	grouped := []byte(`{"Category":"work","list":["a","b"]}`)
	parsed, err = Parse(grouped, "json")
	if err != nil || len(parsed) != 2 {
		t.Fatalf("grouped parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Password != "a" || len(parsed[0].Entry.Tags) != 1 || parsed[0].Entry.Tags[0] != "work" {
		t.Fatalf("grouped entry = %+v", parsed[0].Entry)
	}

	mixed := []byte(`{"category":"home","list":[{"password":"c","note":"n"},"d"]}`)
	parsed, err = Parse(mixed, "json")
	if err != nil || len(parsed) != 2 || parsed[0].Entry.Note != "n" || parsed[1].Entry.Tags[0] != "home" {
		t.Fatalf("mixed group parse: %+v err=%v", parsed, err)
	}

	groups := []byte(`[{"Category":"a","list":["1"]},{"Category":"b","list":["2"]}]`)
	parsed, err = Parse(groups, "json")
	if err != nil || len(parsed) != 2 || parsed[1].Entry.Tags[0] != "b" {
		t.Fatalf("group array parse: %+v err=%v", parsed, err)
	}

	categorized := []byte(`[{"password":"x","category":"media"}]`)
	parsed, err = Parse(categorized, "json")
	if err != nil || len(parsed) != 1 || parsed[0].Entry.Tags[0] != "media" {
		t.Fatalf("category alias parse: %+v err=%v", parsed, err)
	}

	var pe *ParseError
	if _, err := Parse([]byte(`42`), "json"); !errors.As(err, &pe) {
		t.Fatalf("scalar JSON error = %v, want ParseError", err)
	}
}

func TestParseCSV(t *testing.T) {
	data := []byte("name,password,tags,note\nNAS,one,x|y,n\nOther,two,,\n")
	parsed, err := Parse(data, "csv")
	if err != nil || len(parsed) != 2 {
		t.Fatalf("CSV parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Name != "NAS" || parsed[0].Entry.Password != "one" || len(parsed[0].Entry.Tags) != 2 {
		t.Fatalf("CSV first = %+v", parsed[0].Entry)
	}
	if parsed[1].Entry.Note != "" || len(parsed[1].Entry.Tags) != 0 {
		t.Fatalf("CSV second = %+v", parsed[1].Entry)
	}

	simple := []byte("category,password,note\nwork,pw1,first\n,,\n,default-pw,\n")
	parsed, err = Parse(simple, "csv")
	if err != nil || len(parsed) != 2 {
		t.Fatalf("simple CSV parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Tags[0] != "work" || parsed[0].Entry.Note != "first" || parsed[0].Entry.Password != "pw1" {
		t.Fatalf("simple CSV first = %+v", parsed[0].Entry)
	}
	if parsed[1].Entry.Password != "default-pw" || len(parsed[1].Entry.Tags) != 0 || parsed[1].Entry.Name != "" {
		t.Fatalf("simple CSV second = %+v", parsed[1].Entry)
	}

	var pe *ParseError
	if _, err := Parse([]byte("name,note\na,b\n"), "csv"); !errors.As(err, &pe) {
		t.Fatalf("CSV without password column error = %v, want ParseError", err)
	}
}

func TestParseTXT(t *testing.T) {
	data := []byte("\xEF\xBB\xBF pw-one \n\n\t\npw-two\r\npw-three\n   \n")
	parsed, err := Parse(data, "txt")
	if err != nil || len(parsed) != 3 {
		t.Fatalf("TXT parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Password != "pw-one" || parsed[1].Entry.Password != "pw-two" || parsed[2].Entry.Password != "pw-three" {
		t.Fatalf("TXT entries = %+v", parsed)
	}
	if parsed[0].Index != 1 || parsed[1].Index != 4 || parsed[2].Index != 5 {
		t.Fatalf("TXT line indexes = %d, %d, %d", parsed[0].Index, parsed[1].Index, parsed[2].Index)
	}
	if parsed[0].Entry.Name != "" || len(parsed[0].Entry.Tags) != 0 {
		t.Fatalf("TXT entry should be password-only: %+v", parsed[0].Entry)
	}
}

func TestImportMergeAndConflicts(t *testing.T) {
	s, _, _ := newService(t)
	uid := "2000"
	mustCreate(t, s, uid, "a", "1")

	data := []byte(`[
		{"name":"a","password":"1"},
		{"name":"a","password":"2"},
		{"name":"b","password":"2"},
		{"name":"","password":""}
	]`)
	res, err := s.Import(uid, data, "json", false)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res.Total != 4 || res.Imported != 1 || res.Skipped != 2 || len(res.Conflicts) != 1 || len(res.Invalid) != 1 {
		t.Fatalf("import result = %+v", res)
	}
	if res.Conflicts[0].Name != "a" || res.Invalid[0].Index != 4 {
		t.Fatalf("conflict/invalid = %+v / %+v", res.Conflicts[0], res.Invalid[0])
	}
	if len(res.ImportedIDs) != 1 || res.ImportedIDs[0] == "" {
		t.Fatalf("imported ids = %+v", res.ImportedIDs)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}
	if entries[0].Name != "a" || entries[0].Password != "1" {
		t.Fatalf("conflict should keep the original: %+v", entries[0])
	}
	if entries[1].Name != "b" || entries[1].Source != SourceImport || entries[1].Tags[0] != "default" {
		t.Fatalf("imported entry = %+v", entries[1])
	}

	res, err = s.Import(uid, []byte(`[{"name":"a","password":"3","tags":["t"]}]`), "json", true)
	if err != nil {
		t.Fatalf("Import overwrite: %v", err)
	}
	if res.Overwritten != 1 {
		t.Fatalf("overwrite result = %+v", res)
	}
	a, ok, err := s.Get(uid, entries[0].ID)
	if err != nil || !ok || a.Password != "3" || len(a.Tags) != 1 || a.Tags[0] != "t" {
		t.Fatalf("overwritten a = %+v ok=%v err=%v", a, ok, err)
	}
	// 覆盖成库内已有条目的密码时应跳过，保证密码全局唯一。
	res, err = s.Import(uid, []byte(`[{"name":"a","password":"2"}]`), "json", true)
	if err != nil || res.Overwritten != 0 || res.Skipped != 1 {
		t.Fatalf("overwrite with duplicate password = %+v err=%v", res, err)
	}
}

func TestImportTXTAssignsNamesCategoryAndDedupesPasswords(t *testing.T) {
	s, _, _ := newService(t)
	uid := "2002"
	mustCreate(t, s, uid, "existing", "dup")

	res, err := s.Import(uid, []byte("first\n\ndup\nsecond\nfirst\n"), "txt", false)
	if err != nil {
		t.Fatalf("Import: %v", err)
	}
	if res.Total != 4 || res.Imported != 2 || res.Skipped != 2 || len(res.Invalid) != 0 {
		t.Fatalf("import result = %+v", res)
	}
	entries, err := s.List(uid)
	if err != nil || len(entries) != 3 {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}
	for _, e := range entries[1:] {
		if e.Name == "" || len(e.Tags) != 1 || e.Tags[0] != "default" {
			t.Fatalf("imported entry = %+v", e)
		}
	}
	if entries[1].Name == entries[2].Name {
		t.Fatalf("auto names must be unique: %+v", entries)
	}
	if len(res.ImportedIDs) != 2 || res.ImportedIDs[0] != entries[1].ID || res.ImportedIDs[1] != entries[2].ID {
		t.Fatalf("imported ids = %+v", res.ImportedIDs)
	}

	if _, err := s.SetCategory(uid, res.ImportedIDs, "新建分类"); err != nil {
		t.Fatalf("SetCategory: %v", err)
	}
	entries, err = s.List(uid)
	if err != nil || entries[1].Tags[0] != "新建分类" || entries[2].Tags[0] != "新建分类" || entries[0].Tags[0] != "default" {
		t.Fatalf("entries after SetCategory = %+v err=%v", entries, err)
	}
}

func TestImportRejectsEmptyAndUnknownFormat(t *testing.T) {
	s, _, _ := newService(t)
	uid := "2001"
	var pe *ParseError
	if _, err := s.Import(uid, nil, "json", false); !errors.As(err, &pe) {
		t.Fatalf("empty import error = %v, want ParseError", err)
	}
	if _, err := s.Import(uid, []byte("x"), "xml", false); !errors.As(err, &pe) {
		t.Fatalf("unknown format error = %v, want ParseError", err)
	}
	if _, err := s.Import(uid, []byte(strings.Repeat("x", MaxImportBytes+1)), "txt", false); !errors.As(err, &pe) {
		t.Fatalf("oversize import error = %v, want ParseError", err)
	}
}

func TestDeleteMany(t *testing.T) {
	s, _, _ := newService(t)
	uid := "2003"
	a := mustCreate(t, s, uid, "a", "pw-a")
	b := mustCreate(t, s, uid, "b", "pw-b")
	c := mustCreate(t, s, uid, "c", "pw-c")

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

func TestFormatDetection(t *testing.T) {
	cases := map[string]string{
		"x.JSON": "json", "x.csv": "csv", "x.txt": "txt",
		"application/json": "json", "text/csv": "csv", "text/plain": "txt",
		"xml": "", "": "",
	}
	for in, want := range cases {
		if got := NormalizeFormat(in); got != want {
			t.Fatalf("NormalizeFormat(%q) = %q, want %q", in, got, want)
		}
	}
	if got := FormatFromName("vault.CSV"); got != "csv" {
		t.Fatalf("FormatFromName = %q", got)
	}
}
