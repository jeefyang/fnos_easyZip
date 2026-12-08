package engine

import (
	"context"
	"easyzip/internal/apperr"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// realManager 按环境变量装配真实引擎；没有二进制时跳过，避免 CI 依赖本机安装。
func realManager(t *testing.T) *Manager {
	t.Helper()
	seven := os.Getenv("EASYZIP_7ZZ")
	bsd := os.Getenv("EASYZIP_BSDTAR")
	unrar := os.Getenv("EASYZIP_UNRAR")
	if seven == "" && bsd == "" && unrar == "" {
		t.Skip("set EASYZIP_7ZZ / EASYZIP_BSDTAR / EASYZIP_UNRAR to run integration tests")
	}
	return NewManager(Paths{SevenZip: seven, Bsdtar: bsd, Unrar: unrar}, 60*time.Second)
}

func testdata(name string) string {
	return filepath.Join("testdata", name)
}

func TestIntegrationTarGzTwoStageList(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	res, err := m.List(context.Background(), ListRequest{Archive: testdata("t.tgz")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "a.txt" {
		t.Fatalf("two-stage list: %+v", res.Entries)
	}
	if res.Entries[0].Size != 5 {
		t.Fatalf("size: %+v", res.Entries[0])
	}
}

func TestIntegrationTarGzTwoStageExtract(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("t.tgz"), Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello" {
		t.Fatalf("content: %q", got)
	}
	if _, err := os.Stat(filepath.Join(dest, "t.tar")); !os.IsNotExist(err) {
		t.Fatalf("intermediate tar leaked: %v", err)
	}
}

func TestIntegrationTarBz2AndXz(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	for _, name := range []string{"t.tbz", "t.txz"} {
		t.Run(name, func(t *testing.T) {
			dest := t.TempDir()
			if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata(name), Dest: dest}, nil); err != nil {
				t.Fatal(err)
			}
			if _, err := os.Stat(filepath.Join(dest, "a.txt")); err != nil {
				t.Fatal(err)
			}
		})
	}
}

func TestIntegrationTarZstOneStep(t *testing.T) {
	m := realManager(t)
	if m.Paths.Bsdtar == "" {
		t.Skip("bsdtar not configured")
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("t.tar.zst"), Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dest, "a.txt")); err != nil {
		t.Fatal(err)
	}
}

func TestIntegrationZipEncrypted(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("enc_known.zip"), Dest: dest, Password: "password", Encrypted: true}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "secret.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "secret payload\n" {
		t.Fatalf("content: %q", got)
	}
}

func TestIntegrationPlainZipAnd7z(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	for _, name := range []string{"plain.zip", "plain.7z"} {
		t.Run(name, func(t *testing.T) {
			dest := t.TempDir()
			if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata(name), Dest: dest}, nil); err != nil {
				t.Fatal(err)
			}
			got, err := os.ReadFile(filepath.Join(dest, "plain.txt"))
			if err != nil {
				t.Fatal(err)
			}
			if string(got) != "plain payload\n" {
				t.Fatalf("content: %q", got)
			}
		})
	}
}

func TestIntegrationEncrypted7zPasswordRequired(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("enc_known.7z"), Dest: t.TempDir()}, nil)
	if codeOf(err) != "PASSWORD_REQUIRED" {
		t.Fatalf("extract without password: want PASSWORD_REQUIRED, got %v", err)
	}
	if _, err := m.List(context.Background(), ListRequest{Archive: testdata("enc_known.7z")}); codeOf(err) != "PASSWORD_REQUIRED" {
		t.Fatalf("list without password: want PASSWORD_REQUIRED, got %v", err)
	}
	// 同一份头加密包在带密码时必须能从 stdin 读到密码并列出内容。
	res, err := m.List(context.Background(), ListRequest{Archive: testdata("enc_known.7z"), Password: "password"})
	if err != nil {
		t.Fatalf("list with password: %v", err)
	}
	if len(res.Entries) == 0 || res.Entries[0].Name != "secret.txt" {
		t.Fatalf("entries: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: testdata("enc_known.7z"), Password: "password"}); err != nil {
		t.Fatalf("test with password: %v", err)
	}
}

func TestIntegrationWrongPasswordClassified(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("enc2.7z"), Dest: t.TempDir(), Password: "wrong", Encrypted: true}, nil)
	if codeOf(err) != "PASSWORD_WRONG" {
		t.Fatalf("want PASSWORD_WRONG, got %v", err)
	}
}

func TestIntegrationCorruptAndMissingVolume(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}

	work := t.TempDir()
	broken := filepath.Join(work, "broken.zip")
	if err := os.WriteFile(broken, []byte("PK\x03\x04 this is not really a zip"), 0o600); err != nil {
		t.Fatal(err)
	}
	err := m.Extract(context.Background(), ExtractRequest{Archive: broken, Dest: t.TempDir()}, nil)
	if codeOf(err) != "ARCHIVE_CORRUPT" {
		t.Fatalf("broken zip: want ARCHIVE_CORRUPT, got %v", err)
	}

	first, err := os.ReadFile(testdata("split.7z.001"))
	if err != nil {
		t.Fatal(err)
	}
	only := filepath.Join(work, "split.7z.001")
	if err := os.WriteFile(only, first, 0o600); err != nil {
		t.Fatal(err)
	}
	err = m.Extract(context.Background(), ExtractRequest{Archive: only, Dest: t.TempDir()}, nil)
	if codeOf(err) != "MISSING_VOLUME" {
		t.Fatalf("missing volume: want MISSING_VOLUME, got %v", err)
	}
}

func TestIntegrationZipSplitZ01(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	res, err := m.List(context.Background(), ListRequest{Archive: testdata("multi.z01")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 2 {
		t.Fatalf("entries: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: testdata("multi.z01")}); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("multi.z01"), Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "a.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello from z01\n" {
		t.Fatalf("content: %q", got)
	}
	st, err := os.Stat(filepath.Join(dest, "b.bin"))
	if err != nil || st.Size() != 3000 {
		t.Fatalf("b.bin: %v %v", st, err)
	}
}

func TestIntegrationZipSplitNumericVolumes(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	res, err := m.List(context.Background(), ListRequest{Archive: testdata("zipvol.zip.001")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "rnd.bin" || res.Entries[0].Size != 6000 {
		t.Fatalf("entries: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: testdata("zipvol.zip.001")}); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("zipvol.zip.001"), Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dest, "rnd.bin"))
	if err != nil || st.Size() != 6000 {
		t.Fatalf("rnd.bin: %v %v", st, err)
	}
}

// name.001 没有可识别的内层扩展名，路由必须按“交给 7zz 探测内容”处理。
func TestIntegrationBare001Volumes(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	dir := t.TempDir()
	for _, ext := range []string{".001", ".002", ".003", ".004"} {
		src, err := os.ReadFile(testdata("split.7z" + ext))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, "bare"+ext), src, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	head := filepath.Join(dir, "bare.001")
	res, err := m.List(context.Background(), ListRequest{Archive: head})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "big.bin" {
		t.Fatalf("entries: %+v", res.Entries)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: head, Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(dest, "big.bin"))
	if err != nil || st.Size() != 3000 {
		t.Fatalf("big.bin: %v %v", st, err)
	}
}

func TestIntegrationRar5(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	res, err := m.List(context.Background(), ListRequest{Archive: testdata("rar5.rar")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "helloworld.txt" {
		t.Fatalf("entries: %+v", res.Entries)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("rar5.rar"), Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(dest, "helloworld.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello libarchive test suite!\n" {
		t.Fatalf("content: %q", got)
	}

	// 纯数据 RAR5：只校验尺寸，确保路由与解压链路都走通。
	big := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("comp.rar"), Dest: big}, nil); err != nil {
		t.Fatal(err)
	}
	st, err := os.Stat(filepath.Join(big, "test.bin"))
	if err != nil || st.Size() != 1200 {
		t.Fatalf("comp.rar: %v %v", st, err)
	}
}

func TestIntegrationCompress7zEncrypted(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	work := t.TempDir()
	src := filepath.Join(work, "note.txt")
	if err := os.WriteFile(src, []byte("hello compress\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(work, "out.7z")
	err := m.Compress(context.Background(), CompressRequest{
		Sources:  []string{src},
		Dest:     dest,
		Format:   "7z",
		Password: "vault-pw",
		Level:    5,
	}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(dest); err != nil || st.Size() == 0 {
		t.Fatalf("archive not written: %v", err)
	}

	// 头加密：无密码必须报密码错误，而不是把空串当密码。
	if _, err := m.List(context.Background(), ListRequest{Archive: dest}); err == nil {
		t.Fatal("encrypted archive must not list without password")
	}

	res, err := m.List(context.Background(), ListRequest{Archive: dest, Password: "vault-pw"})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "note.txt" {
		t.Fatalf("entries: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: dest, Password: "vault-pw"}); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: dest, Dest: out, Password: "vault-pw", Encrypted: true}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "hello compress\n" {
		t.Fatalf("content: %q", got)
	}
}

func TestIntegrationCompressTarGz(t *testing.T) {
	m := realManager(t)
	if m.Paths.Bsdtar == "" {
		t.Skip("bsdtar not configured")
	}
	work := t.TempDir()
	if err := os.WriteFile(filepath.Join(work, "note.txt"), []byte("tar payload\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	dest := filepath.Join(work, "out.tar.gz")
	if err := m.Compress(context.Background(), CompressRequest{
		Sources: []string{"note.txt"},
		Dest:    dest,
		Format:  "tar.gz",
		WorkDir: work,
	}, nil); err != nil {
		t.Fatal(err)
	}
	out := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: dest, Dest: out}, nil); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(out, "note.txt"))
	if err != nil {
		t.Fatal(err)
	}
	if string(got) != "tar payload\n" {
		t.Fatalf("content: %q", got)
	}
}

func TestIntegrationSplit7z(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	res, err := m.List(context.Background(), ListRequest{Archive: testdata("split.7z.001")})
	if err != nil {
		t.Fatal(err)
	}
	if len(res.Entries) != 1 || res.Entries[0].Name != "big.bin" {
		t.Fatalf("split list: %+v", res.Entries)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: testdata("split.7z.001"), Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dest, "big.bin")); err != nil || st.Size() != 3000 {
		t.Fatalf("split extract: %v", err)
	}
}

// rar3OldEntries 返回按 / 归一化后的条目名到大小映射，避免 Windows 下
// 7zz 用反斜杠分隔路径导致断言漂移。
func rar3OldEntries(t *testing.T, entries []Entry) map[string]int64 {
	t.Helper()
	out := make(map[string]int64, len(entries))
	for _, e := range entries {
		name := strings.ReplaceAll(e.Name, "\\", "/")
		out[name] = e.Size
	}
	return out
}

func TestIntegrationRarOldStyleR00Volumes(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	rarc := testdata("rar3-old.rar")
	res, err := m.List(context.Background(), ListRequest{Archive: rarc})
	if err != nil {
		t.Fatal(err)
	}
	got := rar3OldEntries(t, res.Entries)
	if got["vols/bigfile.txt"] != 205000 || got["vols/smallfile.txt"] != 2050 {
		t.Fatalf("r00 list: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: rarc}); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: rarc, Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dest, "vols", "bigfile.txt")); err != nil || st.Size() != 205000 {
		t.Fatalf("r00 bigfile: %v", err)
	}
	if st, err := os.Stat(filepath.Join(dest, "vols", "smallfile.txt")); err != nil || st.Size() != 2050 {
		t.Fatalf("r00 smallfile: %v", err)
	}
}

func TestIntegrationRarPartNVolumes(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" && m.Paths.Unrar == "" {
		t.Skip("neither 7zz nor unrar configured")
	}
	rarc := testdata("rar3-vols.part1.rar")
	res, err := m.List(context.Background(), ListRequest{Archive: rarc})
	if err != nil {
		t.Fatal(err)
	}
	got := rar3OldEntries(t, res.Entries)
	if got["vols/bigfile.txt"] != 205000 || got["vols/smallfile.txt"] != 2050 {
		t.Fatalf("partN list: %+v", res.Entries)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: rarc, Dest: dest}, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dest, "vols", "bigfile.txt")); err != nil || st.Size() != 205000 {
		t.Fatalf("partN bigfile: %v", err)
	}
}

func TestIntegrationRar5HeaderEncrypted(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	rarc := testdata("rar5-hpsw.rar")
	_, err := m.List(context.Background(), ListRequest{Archive: rarc})
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodePasswordRequired {
		t.Fatalf("list without password: want PASSWORD_REQUIRED, got %v", err)
	}
	res, err := m.List(context.Background(), ListRequest{Archive: rarc, Password: "password"})
	if err != nil {
		t.Fatal(err)
	}
	got := rar3OldEntries(t, res.Entries)
	if got["stest1.txt"] != 2048 || got["stest2.txt"] != 2048 {
		t.Fatalf("rar5 hpsw list: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: rarc, Password: "password"}); err != nil {
		t.Fatal(err)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: rarc, Dest: dest, Password: "password", Encrypted: true}, nil); err != nil {
		t.Fatal(err)
	}
	if st, err := os.Stat(filepath.Join(dest, "stest1.txt")); err != nil || st.Size() != 2048 {
		t.Fatalf("rar5 hpsw extract: %v", err)
	}
	bad := t.TempDir()
	err = m.Extract(context.Background(), ExtractRequest{Archive: rarc, Dest: bad, Password: "wrong", Encrypted: true}, nil)
	if !errors.As(err, &ae) || ae.Code != apperr.CodePasswordWrong {
		t.Fatalf("wrong password: want PASSWORD_WRONG, got %v", err)
	}
}

func TestIntegrationRar3DataEncrypted(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	rarc := testdata("rar3-comment-psw.rar")
	res, err := m.List(context.Background(), ListRequest{Archive: rarc})
	if err != nil {
		t.Fatal(err)
	}
	got := rar3OldEntries(t, res.Entries)
	if got["file1.txt"] != 0 || got["file2.txt"] != 0 {
		t.Fatalf("rar3 psw list: %+v", res.Entries)
	}
	if err := m.Test(context.Background(), TestRequest{Archive: rarc, Password: "password"}); err != nil {
		t.Fatal(err)
	}
	var ae *apperr.Error
	bad := t.TempDir()
	err = m.Extract(context.Background(), ExtractRequest{Archive: rarc, Dest: bad, Password: "wrong", Encrypted: true}, nil)
	if !errors.As(err, &ae) || ae.Code != apperr.CodePasswordWrong {
		t.Fatalf("wrong password: want PASSWORD_WRONG, got %v", err)
	}
	dest := t.TempDir()
	if err := m.Extract(context.Background(), ExtractRequest{Archive: rarc, Dest: dest, Password: "password", Encrypted: true}, nil); err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"file1.txt", "file2.txt"} {
		if _, err := os.Stat(filepath.Join(dest, name)); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
	}
}

func TestIntegrationRarMissingVolume(t *testing.T) {
	m := realManager(t)
	if m.Paths.SevenZip == "" {
		t.Skip("7zz not configured")
	}
	dir := t.TempDir()
	for _, name := range []string{"rar3-old.rar", "rar3-old.r01"} {
		b, err := os.ReadFile(testdata(name))
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, name), b, 0o600); err != nil {
			t.Fatal(err)
		}
	}
	err := m.Extract(context.Background(), ExtractRequest{Archive: filepath.Join(dir, "rar3-old.rar"), Dest: filepath.Join(dir, "out")}, nil)
	var ae *apperr.Error
	if !errors.As(err, &ae) || ae.Code != apperr.CodeMissingVolume {
		t.Fatalf("want MISSING_VOLUME, got %v", err)
	}
}
