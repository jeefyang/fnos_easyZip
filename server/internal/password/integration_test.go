package password

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"easyzip/internal/engine"
	"easyzip/internal/store"
	"easyzip/internal/vault"
)

// 真实引擎集成测试：未设置 EASYZIP_7ZZ 时跳过。
func TestIntegrationProbeEncryptedFixtures(t *testing.T) {
	seven := os.Getenv("EASYZIP_7ZZ")
	if seven == "" {
		t.Skip("set EASYZIP_7ZZ to run integration tests")
	}
	st, err := store.New(t.TempDir())
	if err != nil {
		t.Fatalf("store.New: %v", err)
	}
	v := vault.New(st)
	if _, err := v.Create("1000", vault.Entry{Name: "fixture", Password: "password"}, false); err != nil {
		t.Fatalf("vault.Create: %v", err)
	}
	manager := engine.NewManager(engine.Paths{SevenZip: seven}, 60*time.Second)
	svc := New(st, v, manager)

	fixtures := []string{"enc_known.zip", "enc_known.7z", "rar5-hpsw.rar"}
	for _, name := range fixtures {
		archive, err := filepath.Abs(filepath.Join("..", "engine", "testdata", name))
		if err != nil {
			t.Fatalf("abs %s: %v", name, err)
		}
		res, err := svc.Try(context.Background(), Request{UID: "1000", Archive: archive, Auto: true})
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if res.Hit == nil || res.Hit.Password != "password" {
			t.Fatalf("%s: result = %+v", name, res)
		}
	}
}
