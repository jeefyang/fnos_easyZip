// easyzip 常驻服务入口。
//
// 生产：cmd/main 启动本二进制，监听 ${TRIM_APPDEST}/app.sock，由飞牛统一网关转发。
// 开发：--addr 127.0.0.1:8737 走 TCP，便于本机调试；只允许回环地址。
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"easyzip/internal/authz"
	"easyzip/internal/compress"
	"easyzip/internal/engine"
	"easyzip/internal/extract"
	"easyzip/internal/httpapi"
	"easyzip/internal/identity"
	"easyzip/internal/job"
	"easyzip/internal/password"
	"easyzip/internal/paths"
	"easyzip/internal/platform"
	"easyzip/internal/store"
	"easyzip/internal/updater"
	"easyzip/internal/vault"
)

var version = "0.1.0-dev"

type multiFlag []string

func (m *multiFlag) String() string     { return strings.Join(*m, ",") }
func (m *multiFlag) Set(v string) error { *m = append(*m, v); return nil }

func main() {
	var (
		socket         = flag.String("socket", "", "Unix socket 路径（生产模式）")
		addr           = flag.String("addr", "", "TCP 监听地址（开发模式，仅允许 127.0.0.1）")
		dataDir        = flag.String("data", "", "数据根目录（默认 $TRIM_PKGVAR 或 ./tmp/data）")
		wwwDir         = flag.String("www", "", "前端静态目录（默认 $TRIM_APPDEST/www 或 ./web/dist）")
		platformSocket = flag.String("platform-socket", "", "飞牛平台 API unix socket（默认 $TRIM_API_SOCKET 或系统路径）")
		devUser        = flag.Int("dev-user", 0, "开发模式合成身份 uid（>0 生效；TCP 下使用）")
		devName        = flag.String("dev-name", "dev", "开发模式合成身份用户名")
		devAdmin       = flag.Bool("dev-admin", false, "开发模式合成身份是否管理员")
		showVer        = flag.Bool("version", false, "打印版本后退出")
		healthCheck    = flag.Bool("healthcheck", false, "探测 --socket 上的 /healthz 后退出（供 cmd/main 等待就绪）")
	)
	var allowRoots multiFlag
	flag.Var(&allowRoots, "allow-root", "允许访问的根目录（可重复；开发模式使用）")
	flag.Parse()

	if *showVer {
		fmt.Println(version)
		return
	}
	if *healthCheck {
		os.Exit(runHealthCheck(*socket))
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	data := firstNonEmpty(*dataDir, os.Getenv("TRIM_PKGVAR"), filepath.Join(".", "tmp", "data"))
	if err := os.MkdirAll(data, 0o700); err != nil {
		slog.Error("create data dir", "err", err)
		os.Exit(1)
	}
	// 前端目录优先级：热更 $TRIM_PKGVAR/www → 显式 --www → 安装包 target/www → 开发产物。
	// 每个候选都要有 index.html；--www 可能指向刚被回滚删除的热更目录。
	www := ""
	wwwCandidates := []string{
		filepath.Join(data, "www"), *wwwDir, envJoin("TRIM_APPDEST", "www"), filepath.Join(".", "web", "dist"),
	}
	for _, c := range wwwCandidates {
		if c != "" && hasIndex(c) {
			www = c
			break
		}
	}
	if www == "" {
		www = firstNonEmpty(*wwwDir, envJoin("TRIM_APPDEST", "www"), filepath.Join(".", "web", "dist"))
	}

	roots := append([]string{}, allowRoots...)
	roots = append(roots, splitList(os.Getenv("TRIM_DATA_ACCESSIBLE_PATHS"))...)
	roots = append(roots, splitList(os.Getenv("TRIM_DATA_SHARE_PATHS"))...)
	guard := paths.NewGuard(roots)

	st, err := store.New(data)
	if err != nil {
		slog.Error("open store", "err", err)
		os.Exit(1)
	}

	apiSocket := firstNonEmpty(*platformSocket, os.Getenv("TRIM_API_SOCKET"), platform.DefaultSocket)
	platformClient := platform.NewClient(apiSocket, os.Getenv("TRIM_API_TOKEN"), "easyzip")
	users := authz.NewUserDirs(data)
	access := authz.New(guard, platformClient)
	eng := engine.NewManager(engine.Discover(firstNonEmpty(os.Getenv("TRIM_APPDEST"), ".")), 0)
	vaultSvc := vault.New(st)
	jobs := job.NewManager(st, access, extract.New(eng, access), 2)
	jobs.SetPasswordTrier(password.New(st, vaultSvc, eng))
	jobs.SetCompressor(compress.New(eng, access))

	upd := updater.New(data, builtinVersion(), builtinBinary(), cmdMainPath())
	restartCh := make(chan string, 1)
	srv := &httpapi.Server{
		Version:             version,
		DataDir:             data,
		WwwDir:              www,
		TrustGatewayHeaders: *socket != "",
		Users:               users,
		Access:              access,
		Guard:               guard,
		Platform:            platformClient,
		Jobs:                jobs,
		Vault:               vaultSvc,
		Engine:              eng,
		Store:               st,
		Updater:             upd,
		StartedAt:           time.Now(),
	}
	if runtime.GOOS != "windows" {
		srv.RequestRestart = func(bin string) {
			select {
			case restartCh <- bin:
			default:
			}
		}
	}
	if *socket == "" && *devUser > 0 {
		srv.DevIdentity = &identity.Identity{UID: *devUser, Username: *devName, IsAdmin: *devAdmin}
	}

	ln, err := listen(*socket, *addr)
	if err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}

	httpSrv := &http.Server{
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       60 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()
	jobs.Start(ctx)

	go func() {
		slog.Info("ready", "version", version, "www", www, "roots", guard.Roots(),
			"trustedGatewayHeaders", srv.TrustGatewayHeaders, "platform", platformClient.Configured(),
			"listen", ln.Addr().String())
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve", "err", err)
			stop()
		}
	}()

	var restartBin string
	select {
	case <-ctx.Done():
	case restartBin = <-restartCh:
	}
	if restartBin != "" {
		// 热更：任务已停、HTTP 已排空，exec 新二进制并保持 PID。
		slog.Info("hot update restart", "binary", restartBin)
		stop()
		jobs.Stop()
		shutdownCtx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		_ = httpSrv.Shutdown(shutdownCtx)
		cancel()
		if *socket != "" {
			_ = os.Remove(*socket)
		}
		if err := updater.Exec(restartBin, os.Args, os.Environ()); err != nil {
			slog.Error("exec new binary", "err", err)
			os.Exit(1)
		}
		return
	}
	slog.Info("shutting down")
	jobs.Stop()
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if *socket != "" {
		_ = os.Remove(*socket)
	}
}

// builtinVersion 读取安装包内置二进制的版本，作为回滚目标版本。
// 热更进程运行时 version 是热更版本，不能代表 target/bin 里的出厂版本。
func builtinVersion() string {
	bin := builtinBinary()
	if bin == "" {
		return version
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	out, err := exec.CommandContext(ctx, bin, "--version").Output()
	if err != nil {
		return version
	}
	got := strings.TrimSpace(string(out))
	if got == "" {
		return version
	}
	return got
}

// builtinBinary 返回安装包内置二进制，供回滚到出厂版本时使用。
// 优先 TRIM_APPDEST/bin/easyzip；开发环境退化为当前可执行文件。
func builtinBinary() string {
	for _, c := range []string{
		envJoin("TRIM_APPDEST", "bin", "easyzip"),
		envJoin("TRIM_APPDEST", "app", "bin", "easyzip"),
	} {
		if c != "" && exists(c) {
			return c
		}
	}
	self, err := os.Executable()
	if err != nil {
		return ""
	}
	if resolved, err := filepath.EvalSymlinks(self); err == nil {
		return resolved
	}
	return self
}

// cmdMainPath 返回生命周期脚本路径，热更 exec 前用它拉起 30 秒看门狗。
func cmdMainPath() string {
	c := envJoin("TRIM_APPDEST", "cmd", "main")
	if c == "" || !exists(c) {
		return ""
	}
	return c
}

func exists(p string) bool {
	_, err := os.Stat(p)
	return err == nil
}

func hasIndex(dir string) bool {
	return exists(filepath.Join(dir, "index.html"))
}

// listen 优先使用 Unix Socket；否则使用 127.0.0.1 上的 TCP。
func listen(socket, addr string) (net.Listener, error) {
	if socket != "" {
		_ = os.Remove(socket)
		if err := os.MkdirAll(filepath.Dir(socket), 0o755); err != nil {
			return nil, err
		}
		return net.Listen("unix", socket)
	}
	if addr == "" {
		addr = "127.0.0.1:8737"
	}
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, err
	}
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return nil, fmt.Errorf("只允许监听 127.0.0.1，收到: %s", host)
	}
	return net.Listen("tcp", addr)
}

func firstNonEmpty(vals ...string) string {
	for _, v := range vals {
		if strings.TrimSpace(v) != "" {
			return v
		}
	}
	return ""
}

func envJoin(key string, parts ...string) string {
	base := os.Getenv(key)
	if base == "" {
		return ""
	}
	return filepath.Join(append([]string{base}, parts...)...)
}

// splitList 解析 TRIM_DATA_ACCESSIBLE_PATHS / TRIM_DATA_SHARE_PATHS。
//
// 飞牛在不同版本里可能注入 JSON 数组或分隔符文本，两种都要接受：
// JSON 数组按原样解析；文本按换行、分号与平台路径分隔符拆分。
// 只保留绝对路径并去重，相对路径直接丢弃。
func splitList(v string) []string {
	text := strings.TrimSpace(v)
	if text == "" {
		return nil
	}

	values := splitPathText(text)
	if strings.HasPrefix(text, "[") {
		var decoded []string
		if err := json.Unmarshal([]byte(text), &decoded); err == nil {
			values = decoded
		}
	}

	out := make([]string, 0, len(values))
	seen := make(map[string]bool, len(values))
	for _, p := range values {
		p = strings.TrimSpace(p)
		if p == "" || !filepath.IsAbs(p) {
			continue
		}
		p = filepath.Clean(p)
		if seen[p] {
			continue
		}
		seen[p] = true
		out = append(out, p)
	}
	return out
}

func splitPathText(text string) []string {
	sep := rune(os.PathListSeparator)
	return strings.FieldsFunc(text, func(r rune) bool {
		return r == '\n' || r == '\r' || r == ';' || r == sep
	})
}

// runHealthCheck 用 unix socket 请求 /healthz，供 cmd/main 等待服务真正就绪。
func runHealthCheck(socket string) int {
	if socket == "" {
		fmt.Fprintln(os.Stderr, "--healthcheck 需要 --socket")
		return 2
	}
	transport := &http.Transport{
		DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", socket)
		},
	}
	defer transport.CloseIdleConnections()
	client := &http.Client{Transport: transport, Timeout: 2 * time.Second}
	resp, err := client.Get("http://easyzip/healthz")
	if err != nil {
		return 1
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return 1
	}
	return 0
}
