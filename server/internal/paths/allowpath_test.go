package paths

import (
	"os"
	"path/filepath"
	"testing"
)

func TestAllowPathRegistersFileAndDirectory(t *testing.T) {
	root := t.TempDir()
	file := filepath.Join(root, "a.7z.001")
	if err := os.WriteFile(file, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	g := NewGuard(nil)
	if g.UnderRoot(file) {
		t.Fatal("file should not be allowed before AllowPath")
	}
	got, err := g.AllowPath(file)
	if err != nil {
		t.Fatalf("AllowPath(file): %v", err)
	}
	if !g.UnderRoot(got) {
		t.Fatalf("file root = %q, roots=%v", got, g.Roots())
	}

	dir, err := g.AllowPath(root)
	if err != nil {
		t.Fatalf("AllowPath(dir): %v", err)
	}
	if !g.UnderRoot(filepath.Join(dir, "child")) {
		t.Fatal("directory root should allow children")
	}
}

func TestAllowPathRejectsRelativeMissingAndRoot(t *testing.T) {
	g := NewGuard(nil)
	if _, err := g.AllowPath("relative.7z"); err == nil {
		t.Fatal("relative path should fail")
	}
	if _, err := g.AllowPath(filepath.Join(t.TempDir(), "missing")); err == nil {
		t.Fatal("missing path should fail")
	}
	if _, err := g.AllowPath(string(filepath.Separator)); err == nil {
		t.Fatal("filesystem root should fail")
	}
}
