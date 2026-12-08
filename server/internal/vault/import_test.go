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

	var pe *ParseError
	if _, err := Parse([]byte("password\nx\n"), "csv"); !errors.As(err, &pe) {
		t.Fatalf("CSV without name column error = %v, want ParseError", err)
	}
}

func TestParseTXT(t *testing.T) {
	data := []byte("# comment\nNAS\tone\nOther:two\nThird\n")
	parsed, err := Parse(data, "txt")
	if err != nil || len(parsed) != 3 {
		t.Fatalf("TXT parse: %+v err=%v", parsed, err)
	}
	if parsed[0].Entry.Password != "one" || parsed[1].Entry.Password != "two" {
		t.Fatalf("TXT entries = %+v", parsed)
	}
	if parsed[2].Entry.Name != "Third" || parsed[2].Entry.Password != "" {
		t.Fatalf("TXT name-only = %+v", parsed[2].Entry)
	}
	if parsed[0].Index != 2 || parsed[2].Index != 4 {
		t.Fatalf("TXT line indexes = %d, %d", parsed[0].Index, parsed[2].Index)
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
		{"name":"","password":"x"}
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
	entries, err := s.List(uid)
	if err != nil || len(entries) != 2 {
		t.Fatalf("entries = %+v err=%v", entries, err)
	}
	if entries[0].Name != "a" || entries[0].Password != "1" {
		t.Fatalf("conflict should keep the original: %+v", entries[0])
	}
	if entries[1].Name != "b" || entries[1].Source != SourceImport {
		t.Fatalf("imported entry = %+v", entries[1])
	}

	res, err = s.Import(uid, []byte(`[{"name":"a","password":"2","tags":["t"]}]`), "json", true)
	if err != nil {
		t.Fatalf("Import overwrite: %v", err)
	}
	if res.Overwritten != 1 {
		t.Fatalf("overwrite result = %+v", res)
	}
	a, ok, err := s.Get(uid, entries[0].ID)
	if err != nil || !ok || a.Password != "2" || len(a.Tags) != 1 {
		t.Fatalf("overwritten a = %+v ok=%v err=%v", a, ok, err)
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
