// easyzip 常驻服务入口。
//
// 生产：cmd/main 启动本二进制，监听 ${TRIM_APPDEST}/app.sock，由飞牛统一网关转发。
// 开发：--addr 127.0.0.1:8737 走 TCP，便于本机调试；只允许回环地址。
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strings"
	"syscall"
	"time"

	"easyzip/internal/httpapi"
)

var version = "0.1.0-dev"

func main() {
	var (
		socket  = flag.String("socket", "", "Unix socket 路径（生产模式）")
		addr    = flag.String("addr", "", "TCP 监听地址（开发模式，仅允许 127.0.0.1）")
		dataDir = flag.String("data", "", "数据目录（默认 $TRIM_PKGVAR 或 ./tmp/data）")
		wwwDir  = flag.String("www", "", "前端静态目录（默认 $TRIM_APPDEST/www 或 ./web/dist）")
		showVer = flag.Bool("version", false, "打印版本后退出")
	)
	flag.Parse()

	if *showVer {
		fmt.Println(version)
		return
	}

	logger := slog.New(slog.NewJSONHandler(os.Stdout, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	data := firstNonEmpty(*dataDir, os.Getenv("TRIM_PKGVAR"), filepath.Join(".", "tmp", "data"))
	if err := os.MkdirAll(data, 0o700); err != nil {
		slog.Error("create data dir", "err", err)
		os.Exit(1)
	}
	www := firstNonEmpty(*wwwDir, envJoin("TRIM_APPDEST", "www"), filepath.Join(".", "web", "dist"))

	srv := &httpapi.Server{Version: version, DataDir: data, WwwDir: www}

	ln, err := listen(*socket, *addr)
	if err != nil {
		slog.Error("listen", "err", err)
		os.Exit(1)
	}

	httpSrv := &http.Server{
		Handler:           srv.Routes(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, syscall.SIGINT)
	defer stop()

	go func() {
		slog.Info("ready", "version", version, "www", www, "listen", ln.Addr().String())
		if err := httpSrv.Serve(ln); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("serve", "err", err)
			stop()
		}
	}()

	<-ctx.Done()
	slog.Info("shutting down")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	_ = httpSrv.Shutdown(shutdownCtx)
	if *socket != "" {
		_ = os.Remove(*socket)
	}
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
