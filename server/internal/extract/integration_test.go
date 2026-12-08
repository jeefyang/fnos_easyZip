package extract

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"easyzip/internal/authz"
	"easyzip/internal/engine"
	"easyzip/internal/paths"
)

func realService(t *testing.T) (*Service, string) {
	t.Helper()
	p := engine.Paths{
		SevenZip: os.Getenv("EASYZIP_7ZZ"),
		Unrar:    os.Getenv("EASYZIP_UNRAR"),
		Bsdtar:   os.Getenv("EASYZIP_BSDTAR"),
	}
	if p.SevenZip == "" && p.Unrar == "" && p.Bsdtar == "" {
		t.Skip("set EASYZIP_7ZZ / EASYZIP_UNRAR / EASYZIP_BSDTAR to run integration tests")
	}
	root := realPath(t, t.TempDir())
	mgr := engine.NewManager(p, 2*time.Minute)
	access := authz.New(paths.NewGuard([]string{root}), aclChecker{deletable: true})
	return New(mgr, access), root
}

func copyFixture(t *testing.T, root, name string) string {
	t.Helper()
	data, err := os.ReadFile(filepath.Join("..", "engine", "testdata", name))
	if err != nil {
		t.Fatalf("read fixture %s: %v", name, err)
	}
	dst := filepath.Join(root, name)
	if err := os.WriteFile(dst, data, 0o644); err != nil {
		t.Fatalf("write fixture %s: %v", name, err)
	}
	return dst
}

func requireEngine(t *testing.T, svc *Service, kind engine.Kind) {
	t.Helper()
	mgr, ok := svc.Engine.(*engine.Manager)
	if !ok {
		t.Fatalf("integration service must use *engine.Manager, got %T", svc.Engine)
	}
	missing := false
	switch kind {
	case engine.Kind7zz:
		missing = mgr.Paths.SevenZip == ""
	case engine.KindUnrar:
		missing = mgr.Paths.Unrar == ""
	case engine.KindBsdtar:
		missing = mgr.Paths.Bsdtar == ""
	}
	if missing {
		t.Skipf("%s not configured", kind)
	}
}

func TestIntegrationTarGz(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.Kind7zz)
	source := copyFixture(t, root, "t.tgz")

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-tgz", UID: 1000, Source: source, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "t") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "t", "a.txt"))
	mustNotExist(t, source)
	noExtractTemps(t, root)
}

func TestIntegrationPlainZip(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.Kind7zz)
	source := copyFixture(t, root, "plain.zip")

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-zip", UID: 1000, Source: source, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "plain") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "plain", "plain.txt"))
	mustNotExist(t, source)
}

func TestIntegrationSplit7z(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.Kind7zz)
	names := []string{"split.7z.001", "split.7z.002", "split.7z.003", "split.7z.004"}
	for _, name := range names {
		copyFixture(t, root, name)
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-split", UID: 1000, Source: filepath.Join(root, names[1]), DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "split") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "split", "big.bin"))
	for _, name := range names {
		mustNotExist(t, filepath.Join(root, name))
	}
}

func TestIntegrationZipZ01(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.Kind7zz)
	copyFixture(t, root, "multi.zip")
	copyFixture(t, root, "multi.z01")

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-z01", UID: 1000, Source: filepath.Join(root, "multi.z01"), DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target == "" {
		t.Fatal("target empty")
	}
	mustNotExist(t, filepath.Join(root, "multi.zip"))
	mustNotExist(t, filepath.Join(root, "multi.z01"))
}

func TestIntegrationZipNumericVolumes(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.Kind7zz)
	names := []string{"zipvol.zip.001", "zipvol.zip.002", "zipvol.zip.003", "zipvol.zip.004"}
	for _, name := range names {
		copyFixture(t, root, name)
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-zipvol", UID: 1000, Source: filepath.Join(root, names[1]), DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "zipvol") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "zipvol", "rnd.bin"))
	for _, name := range names {
		mustNotExist(t, filepath.Join(root, name))
	}
}

func TestIntegrationRarClassicVolumes(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.KindUnrar)
	names := []string{"rar3-old.rar", "rar3-old.r00", "rar3-old.r01"}
	for _, name := range names {
		copyFixture(t, root, name)
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-rarold", UID: 1000, Source: filepath.Join(root, names[2]), DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "vols") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "vols", "bigfile.txt"))
	for _, name := range names {
		mustNotExist(t, filepath.Join(root, name))
	}
}

func TestIntegrationRarPartVolumes(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.KindUnrar)
	names := []string{"rar3-vols.part1.rar", "rar3-vols.part2.rar", "rar3-vols.part3.rar"}
	for _, name := range names {
		copyFixture(t, root, name)
	}

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-rarpart", UID: 1000, Source: filepath.Join(root, names[1]), DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "vols") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "vols", "bigfile.txt"))
	for _, name := range names {
		mustNotExist(t, filepath.Join(root, name))
	}
}

func TestIntegrationEncrypted7z(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.Kind7zz)
	source := copyFixture(t, root, "enc_known.7z")

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-enc", UID: 1000, Source: source, Password: "password", DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "enc_known") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "enc_known", "secret.txt"))
	mustNotExist(t, source)
}

func TestIntegrationTarZst(t *testing.T) {
	svc, root := realService(t)
	requireEngine(t, svc, engine.KindBsdtar)
	source := copyFixture(t, root, "t.tar.zst")

	res, err := svc.Extract(context.Background(), Request{
		JobID: "it-tzst", UID: 1000, Source: source, DeleteSource: true,
	})
	if err != nil {
		t.Fatalf("Extract: %v", err)
	}
	if res.Target != filepath.Join(root, "t") {
		t.Fatalf("target = %s", res.Target)
	}
	mustExist(t, filepath.Join(root, "t", "a.txt"))
	mustNotExist(t, source)
}
