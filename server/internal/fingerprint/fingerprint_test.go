package fingerprint

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func writeFile(t *testing.T, name, content string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", name, err)
	}
	return path
}

func TestContentIsStableAndSensitive(t *testing.T) {
	a := writeFile(t, "a.bin", "hello")
	first, err := ContentFingerprint(a)
	if err != nil {
		t.Fatalf("ContentFingerprint: %v", err)
	}
	second, err := ContentFingerprint(a)
	if err != nil {
		t.Fatalf("ContentFingerprint again: %v", err)
	}
	if first != second {
		t.Fatalf("fingerprint changed: %q vs %q", first, second)
	}

	b := writeFile(t, "b.bin", "hellO")
	other, err := ContentFingerprint(b)
	if err != nil {
		t.Fatalf("ContentFingerprint other: %v", err)
	}
	if first == other {
		t.Fatalf("different content produced the same fingerprint %q", first)
	}

	if !strings.HasPrefix(first, "5:") {
		t.Fatalf("fingerprint %q should start with the file size", first)
	}
}

func TestContentEmptyFile(t *testing.T) {
	p := writeFile(t, "empty.bin", "")
	got, err := ContentFingerprint(p)
	if err != nil {
		t.Fatalf("ContentFingerprint: %v", err)
	}
	if !strings.HasPrefix(got, "0:") {
		t.Fatalf("empty fingerprint = %q, want size 0 prefix", got)
	}
}

func TestContentMissingFile(t *testing.T) {
	if _, err := ContentFingerprint(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing file must fail")
	}
}
