// fpkaudit 检查 easyzip 的 fpk 结构与载荷。
//
// 校验项：manifest、ui 入口、必需文件、权限位、ELF 架构与静态性、
// vendor.lock.json 的 sha256/字节数、许可证文件。
//
// 用法：fpkaudit -fpk dist/easyzip_0.1.0_x86_64.fpk -lock vendor.lock.json
package main

import (
	"archive/tar"
	"bufio"
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"debug/elf"
	"encoding/hex"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"os"
	"path"
	"strings"
)

func main() {
	fpk := flag.String("fpk", "", "待检查的 .fpk")
	lockPath := flag.String("lock", "vendor.lock.json", "vendor.lock.json 路径")
	flag.Parse()
	if *fpk == "" {
		fail("用法: fpkaudit -fpk <fpk> [-lock vendor.lock.json]")
	}
	if err := audit(*fpk, *lockPath); err != nil {
		fail(err.Error())
	}
}

func fail(msg string) {
	fmt.Fprintln(os.Stderr, "fpkaudit: "+msg)
	os.Exit(1)
}

func audit(fpkPath, lockPath string) error {
	outer, err := readTar(fpkPath)
	if err != nil {
		return fmt.Errorf("读取 fpk: %w", err)
	}
	appTGZ, ok := outer["app.tgz"]
	if !ok {
		return fmt.Errorf("fpk 缺少 app.tgz")
	}
	inner, err := readTarBytes(appTGZ)
	if err != nil {
		return fmt.Errorf("读取 app.tgz: %w", err)
	}

	manifest, ok := outer["manifest"]
	if !ok {
		return fmt.Errorf("fpk 缺少 manifest")
	}
	if err := checkManifest(manifest); err != nil {
		return err
	}
	if err := checkEntry(inner["ui/config"]); err != nil {
		return err
	}

	required := []string{
		"bin/easyzip",
		"vendor/7zip/linux-x64/7zzs",
		"vendor/7zip/linux-x64/License.txt",
		"vendor/unrar/linux-x64/unrar",
		"vendor/unrar/linux-x64/license.txt",
		"vendor/libarchive/linux-x64/bsdtar",
		"vendor/libarchive/linux-x64/COPYING",
		"licenses/NOTICE.md",
		"licenses/100zip-LICENSE",
		"licenses/zlib-LICENSE",
		"licenses/bzip2-LICENSE",
		"licenses/lz4-LICENSE",
		"licenses/zstd-LICENSE",
		"licenses/musl-COPYRIGHT",
		"licenses/GO-LICENSE",
		"ui/config",
		"ui/images/icon_64.png",
		"ui/images/icon_256.png",
		"www/index.html",
	}
	for _, name := range required {
		if _, ok := inner[name]; !ok {
			return fmt.Errorf("载荷缺少 %s", name)
		}
	}

	executable := []string{"bin/easyzip", "vendor/7zip/linux-x64/7zzs",
		"vendor/unrar/linux-x64/unrar", "vendor/libarchive/linux-x64/bsdtar"}
	for _, name := range executable {
		if err := checkExecutable(name, inner[name]); err != nil {
			return err
		}
	}
	for name, mode := range outerModes(fpkPath) {
		if strings.HasPrefix(name, "cmd/") && mode&0o111 == 0 {
			return fmt.Errorf("%s 权限位不是可执行：%o", name, mode)
		}
	}
	for name, mode := range innerModes(appTGZ) {
		wantExec := strings.HasPrefix(name, "bin/") ||
			(path.Base(name) == "7zzs" || path.Base(name) == "7zz" ||
				path.Base(name) == "unrar" || path.Base(name) == "bsdtar")
		if wantExec && mode&0o111 == 0 {
			return fmt.Errorf("%s 权限位不是可执行：%o", name, mode)
		}
	}

	if err := checkVendorLock(lockPath, inner); err != nil {
		return err
	}

	fmt.Printf("OK  manifest=%s platform=x86 ui=easyzip.main\n", manifestValue(manifest, "version"))
	fmt.Printf("OK  载荷 %d 个文件，app.tgz=%d B\n", len(inner), len(appTGZ))
	fmt.Printf("OK  bin/easyzip=%d B 7zzs=%d B unrar=%d B bsdtar=%d B\n",
		len(inner["bin/easyzip"]), len(inner["vendor/7zip/linux-x64/7zzs"]),
		len(inner["vendor/unrar/linux-x64/unrar"]), len(inner["vendor/libarchive/linux-x64/bsdtar"]))
	return nil
}

func checkManifest(data []byte) error {
	want := map[string]string{
		"appname":               "easyzip",
		"platform":              "x86",
		"os_min_version":        "1.2.0401",
		"micro_app":             "true",
		"desktop_uidir":         "ui",
		"desktop_applaunchname": "easyzip.main",
	}
	for key, value := range want {
		if got := manifestValue(data, key); got != value {
			return fmt.Errorf("manifest %s=%q，期望 %q", key, got, value)
		}
	}
	return nil
}

func manifestValue(data []byte, key string) string {
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.SplitN(line, "=", 2)
		if len(parts) == 2 && strings.TrimSpace(parts[0]) == key {
			return strings.TrimSpace(parts[1])
		}
	}
	return ""
}

func checkEntry(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("缺少 ui/config")
	}
	raw := map[string]map[string]struct {
		GatewayPrefix string   `json:"gatewayPrefix"`
		GatewaySocket string   `json:"gatewaySocket"`
		URL           string   `json:"url"`
		FileTypes     []string `json:"fileTypes"`
	}{}
	if err := json.Unmarshal(data, &raw); err != nil {
		return fmt.Errorf("ui/config 不是合法 JSON: %w", err)
	}
	main, ok := raw[".url"]["easyzip.main"]
	if !ok {
		return fmt.Errorf("ui/config 缺少 easyzip.main 入口")
	}
	if main.GatewayPrefix != "/app/easyzip" || main.GatewaySocket != "app.sock" || main.URL != "/app/easyzip/" {
		return fmt.Errorf("easyzip.main 网关配置不正确")
	}
	open, ok := raw[".url"]["easyzip.open"]
	if !ok || len(open.FileTypes) == 0 {
		return fmt.Errorf("ui/config 缺少 easyzip.open 或 fileTypes")
	}
	return nil
}

func checkExecutable(name string, data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("%s 为空", name)
	}
	if !bytes.HasPrefix(data, []byte{0x7f, 'E', 'L', 'F'}) {
		return fmt.Errorf("%s 不是 ELF", name)
	}
	f, err := elf.NewFile(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("%s 解析 ELF 失败: %w", name, err)
	}
	defer f.Close()
	if f.Machine != elf.EM_X86_64 {
		return fmt.Errorf("%s 架构不是 x86_64: %v", name, f.Machine)
	}
	for _, prog := range f.Progs {
		if prog.Type == elf.PT_INTERP {
			return fmt.Errorf("%s 含 PT_INTERP，不是静态二进制", name)
		}
	}
	if libs, err := f.ImportedLibraries(); err == nil && len(libs) > 0 {
		return fmt.Errorf("%s 依赖动态库: %v", name, libs)
	}
	return nil
}

type lockEntry struct {
	File   string `json:"file"`
	SHA256 string `json:"sha256"`
	Bytes  int    `json:"bytes"`
}

func checkVendorLock(lockPath string, inner map[string][]byte) error {
	data, err := os.ReadFile(lockPath)
	if err != nil {
		return fmt.Errorf("读取 vendor.lock.json: %w", err)
	}
	var lock map[string]struct {
		Arch map[string]lockEntry `json:"arch"`
	}
	if err := json.Unmarshal(data, &lock); err != nil {
		return fmt.Errorf("vendor.lock.json 不是合法 JSON: %w", err)
	}
	checked := 0
	for name, engine := range lock {
		for arch, entry := range engine.Arch {
			innerName := strings.TrimPrefix(entry.File, "app/")
			payload, ok := inner[innerName]
			if !ok {
				return fmt.Errorf("%s/%s 未打进 fpk: %s", name, arch, entry.File)
			}
			if len(payload) != entry.Bytes {
				return fmt.Errorf("%s 字节数 %d，期望 %d", entry.File, len(payload), entry.Bytes)
			}
			sum := sha256.Sum256(payload)
			if got := hex.EncodeToString(sum[:]); got != entry.SHA256 {
				return fmt.Errorf("%s sha256=%s，期望 %s", entry.File, got, entry.SHA256)
			}
			checked++
		}
	}
	if checked == 0 {
		return fmt.Errorf("vendor.lock.json 没有可校验的引擎")
	}
	return nil
}

func readTar(file string) (map[string][]byte, error) {
	f, err := os.Open(file)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return readTarReader(f)
}

func readTarBytes(data []byte) (map[string][]byte, error) {
	return readTarReader(bytes.NewReader(data))
}

func readTarReader(r io.Reader) (map[string][]byte, error) {
	br := bufio.NewReader(r)
	magic, err := br.Peek(2)
	if err != nil {
		return nil, err
	}
	var src io.Reader = br
	if magic[0] == 0x1F && magic[1] == 0x8B {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		src = gz
	}
	out := map[string][]byte{}
	tr := tar.NewReader(src)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if hdr.Typeflag != tar.TypeReg && hdr.Typeflag != tar.TypeRegA {
			continue
		}
		data, err := io.ReadAll(tr)
		if err != nil {
			return nil, err
		}
		out[path.Clean(hdr.Name)] = data
	}
	return out, nil
}

func outerModes(file string) map[string]int64 {
	out := map[string]int64{}
	f, err := os.Open(file)
	if err != nil {
		return out
	}
	defer f.Close()
	br := bufio.NewReader(f)
	magic, err := br.Peek(2)
	if err != nil {
		return out
	}
	var src io.Reader = br
	if magic[0] == 0x1F && magic[1] == 0x8B {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return out
		}
		defer gz.Close()
		src = gz
	}
	tr := tar.NewReader(src)
	for {
		hdr, err := tr.Next()
		if err != nil {
			return out
		}
		out[path.Clean(hdr.Name)] = hdr.Mode
	}
}

func innerModes(data []byte) map[string]int64 {
	out := map[string]int64{}
	files, err := readTarHeaders(data)
	if err != nil {
		return out
	}
	return files
}

func readTarHeaders(data []byte) (map[string]int64, error) {
	br := bufio.NewReader(bytes.NewReader(data))
	magic, err := br.Peek(2)
	if err != nil {
		return nil, err
	}
	var src io.Reader = br
	if magic[0] == 0x1F && magic[1] == 0x8B {
		gz, err := gzip.NewReader(br)
		if err != nil {
			return nil, err
		}
		defer gz.Close()
		src = gz
	}
	out := map[string]int64{}
	tr := tar.NewReader(src)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		out[path.Clean(hdr.Name)] = hdr.Mode
	}
	return out, nil
}
