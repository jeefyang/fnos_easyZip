package engine

import (
	"archive/tar"
	"context"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/andybalholm/brotli"
	"github.com/klauspost/compress/zstd"
	"github.com/pierrec/lz4/v4"

	"easyzip/internal/apperr"
)

// nativeEngine 处理 7zz/libarchive 都不便处理的裸流：lz4、br。
// 只做单文件解压；列包结果是一个按去掉后缀命名的条目。
type nativeEngine struct{}

func (n *nativeEngine) Kind() Kind { return KindNative }

func (n *nativeEngine) List(_ context.Context, req ListRequest) (ListResult, error) {
	if isNativeTar(archiveFormat(req.Archive)) {
		return listNativeTar(req.Archive)
	}
	name := nativeOutputName(req.Archive)
	if name == "" {
		return ListResult{}, apperrUnsupported()
	}
	return ListResult{
		Entries:  []Entry{{Name: name, NameRaw: []byte(name)}},
		Encoding: "utf-8",
	}, nil
}

func (n *nativeEngine) Test(ctx context.Context, req TestRequest) error {
	format := normalizeFormat(req.Format)
	if format == "" {
		format = archiveFormat(req.Archive)
	}
	if isNativeTar(format) {
		return testNativeTar(ctx, req.Archive, format)
	}
	rc, err := openNativeFormat(req.Archive, format)
	if err != nil {
		return apperrCorrupt()
	}
	defer rc.Close()
	if _, err := copyWithContext(ctx, io.Discard, rc); err != nil {
		if ctx.Err() != nil {
			return apperrCancelled()
		}
		return withDetail(apperrCorrupt(), err.Error())
	}
	return nil
}

func (n *nativeEngine) Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	if isNativeTar(archiveFormat(req.Archive)) {
		return extractNativeTar(ctx, req, onProgress)
	}
	name := nativeOutputName(req.Archive)
	if name == "" {
		return apperrUnsupported()
	}
	if err := os.MkdirAll(req.Dest, 0o700); err != nil {
		return apperrDestNotWritable()
	}
	rc, err := openNative(req.Archive)
	if err != nil {
		return apperrCorrupt()
	}
	defer rc.Close()

	tmp, err := os.CreateTemp(req.Dest, ".easyzip-native-*")
	if err != nil {
		return apperrDestNotWritable()
	}
	tmpName := tmp.Name()
	cleanup := func() {
		_ = tmp.Close()
		_ = os.Remove(tmpName)
	}
	if _, err := copyWithContext(ctx, tmp, rc); err != nil {
		cleanup()
		if ctx.Err() != nil {
			return apperrCancelled()
		}
		return withDetail(apperrCorrupt(), err.Error())
	}
	if err := tmp.Close(); err != nil {
		_ = os.Remove(tmpName)
		return apperrDestNotWritable()
	}
	final := uniquePath(filepath.Join(req.Dest, name))
	if err := os.Rename(tmpName, final); err != nil {
		_ = os.Remove(tmpName)
		return apperrDestNotWritable()
	}
	if onProgress != nil {
		onProgress(Progress{Percent: 100})
	}
	return nil
}

func (n *nativeEngine) Compress(ctx context.Context, req CompressRequest, onProgress func(Progress)) error {
	switch normalizeFormat(req.Format) {
	case "zst", "lz4", "br":
		return n.compressStream(ctx, req, onProgress)
	case "tar.lz4", "tar.br":
		return n.compressTar(ctx, req, onProgress)
	default:
		return apperrUnsupported()
	}
}

// compressStream 写裸压缩流：只接受单个普通文件（SPEC §7.1 的 zst/lz4/br）。
func (n *nativeEngine) compressStream(ctx context.Context, req CompressRequest, onProgress func(Progress)) error {
	if len(req.Sources) != 1 {
		return apperr.New(apperr.CodeInvalidRequest, "该格式只支持单个文件", "选择单个文件，或改用 tar 格式打包目录")
	}
	src := req.Sources[0]
	st, err := os.Stat(src)
	if err != nil {
		return apperr.NotFound()
	}
	if !st.Mode().IsRegular() {
		return apperr.New(apperr.CodeInvalidRequest, "该格式只支持单个文件", "选择单个文件，或改用 tar 格式打包目录")
	}
	out, err := os.OpenFile(req.Dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return writeError(err)
	}
	sink, err := newCompressor(normalizeFormat(req.Format), out, req.Level)
	if err != nil {
		_ = out.Close()
		return err
	}
	in, err := os.Open(src)
	if err != nil {
		_ = sink.Close()
		_ = out.Close()
		return apperr.NotFound()
	}
	cr := &countingReader{r: in, total: st.Size(), cb: onProgress}
	_, copyErr := copyWithContext(ctx, sink, cr)
	closeSinkErr := sink.Close()
	_ = in.Close()
	closeOutErr := out.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return apperrCancelled()
		}
		return compressError(copyErr)
	}
	if closeSinkErr != nil {
		return compressError(closeSinkErr)
	}
	if closeOutErr != nil {
		return compressError(closeOutErr)
	}
	if onProgress != nil {
		onProgress(Progress{Percent: 100})
	}
	return nil
}

// compressTar 用 Go 打 tar 再套 lz4/brotli，不依赖 bsdtar 的同名支持（SPEC §7.3）。
func (n *nativeEngine) compressTar(ctx context.Context, req CompressRequest, onProgress func(Progress)) error {
	total, err := totalBytes(req.Sources)
	if err != nil {
		return err
	}
	out, err := os.OpenFile(req.Dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o600)
	if err != nil {
		return writeError(err)
	}
	format := normalizeFormat(req.Format)
	sink, err := newCompressor(format, out, req.Level)
	if err != nil {
		_ = out.Close()
		return err
	}
	pw := &progressWriter{w: sink, total: total, cb: onProgress}
	tw := tar.NewWriter(pw)
	err = addSources(ctx, tw, req.Sources)
	if closeErr := tw.Close(); err == nil {
		err = closeErr
	}
	if closeErr := sink.Close(); err == nil {
		err = closeErr
	}
	if closeErr := out.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		if ctx.Err() != nil {
			return apperrCancelled()
		}
		return compressError(err)
	}
	if onProgress != nil {
		onProgress(Progress{Percent: 100})
	}
	return nil
}

func addSources(ctx context.Context, tw *tar.Writer, sources []string) error {
	for _, source := range sources {
		base := filepath.Base(source)
		err := filepath.WalkDir(source, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if err := ctx.Err(); err != nil {
				return err
			}
			rel, err := filepath.Rel(source, path)
			if err != nil {
				return err
			}
			name := base
			if rel != "." {
				name = filepath.ToSlash(filepath.Join(base, rel))
			}
			info, err := d.Info()
			if err != nil {
				return err
			}
			var link string
			if info.Mode()&os.ModeSymlink != 0 {
				if link, err = os.Readlink(path); err != nil {
					return err
				}
			}
			hdr, err := tar.FileInfoHeader(info, link)
			if err != nil {
				return err
			}
			hdr.Name = name
			if info.IsDir() && !strings.HasSuffix(hdr.Name, "/") {
				hdr.Name += "/"
			}
			if err := tw.WriteHeader(hdr); err != nil {
				return err
			}
			if !info.Mode().IsRegular() {
				return nil
			}
			f, err := os.Open(path)
			if err != nil {
				return err
			}
			defer f.Close()
			_, err = copyWithContext(ctx, tw, f)
			return err
		})
		if err != nil {
			return err
		}
	}
	return nil
}

// totalBytes 估算未压缩总量，供原生压缩进度使用；未知大小按 0 计。
func totalBytes(sources []string) (int64, error) {
	var total int64
	for _, source := range sources {
		err := filepath.WalkDir(source, func(_ string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.Type().IsRegular() {
				if info, err := d.Info(); err == nil {
					total += info.Size()
				}
			}
			return nil
		})
		if err != nil {
			return 0, compressError(err)
		}
	}
	return total, nil
}

func newCompressor(format string, dst io.Writer, level int) (io.WriteCloser, error) {
	if level < 0 || level > 9 {
		level = 5
	}
	switch format {
	case "zst":
		return zstd.NewWriter(dst, zstd.WithEncoderLevel(zstd.EncoderLevelFromZstd(level)))
	case "lz4", "tar.lz4":
		w := lz4.NewWriter(dst)
		if err := w.Apply(lz4.CompressionLevelOption(lz4Level(level))); err != nil {
			return nil, apperr.Wrap(err, "初始化 lz4 压缩器失败")
		}
		return w, nil
	case "br", "tar.br":
		return brotli.NewWriterLevel(dst, level), nil
	default:
		return nil, apperrUnsupported()
	}
}

// lz4Level 把 0–9 的 UI 等级映射到 pierrec/lz4 的常量。
func lz4Level(level int) lz4.CompressionLevel {
	switch level {
	case 1:
		return lz4.Level1
	case 2:
		return lz4.Level2
	case 3:
		return lz4.Level3
	case 4:
		return lz4.Level4
	case 5:
		return lz4.Level5
	case 6:
		return lz4.Level6
	case 7:
		return lz4.Level7
	case 8:
		return lz4.Level8
	case 9:
		return lz4.Level9
	default:
		return lz4.Fast
	}
}

type countingReader struct {
	r     io.Reader
	done  int64
	total int64
	cb    func(Progress)
}

func (c *countingReader) Read(p []byte) (int, error) {
	n, err := c.r.Read(p)
	c.done += int64(n)
	if c.cb != nil && c.total > 0 {
		pct := float64(c.done) / float64(c.total) * 100
		if pct > 100 {
			pct = 100
		}
		c.cb(Progress{Percent: pct})
	}
	return n, err
}

type progressWriter struct {
	w     io.Writer
	done  int64
	total int64
	cb    func(Progress)
}

func (p *progressWriter) Write(b []byte) (int, error) {
	n, err := p.w.Write(b)
	p.done += int64(n)
	if p.cb != nil && p.total > 0 {
		pct := float64(p.done) / float64(p.total) * 100
		if pct > 100 {
			pct = 100
		}
		p.cb(Progress{Percent: pct})
	}
	return n, err
}

func writeError(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return apperrDiskFull()
	}
	return apperr.New(apperr.CodeDestNotWritable, "无法写入压缩结果", "检查目标目录权限或磁盘状态")
}

// compressError 归因原生压缩链上的读写失败：磁盘满 → DISK_FULL，
// 权限 → ACL_DENIED，其余按 ENGINE_FAILED 返回，不猜测（SPEC §13）。
func compressError(err error) error {
	if errors.Is(err, syscall.ENOSPC) {
		return apperrDiskFull()
	}
	if errors.Is(err, fs.ErrPermission) {
		return apperr.New(apperr.CodeACLDenied, "没有权限读取压缩源或写入目标", "检查权限后重试")
	}
	return apperrFailed("压缩失败", err)
}

type nativeReader struct {
	io.Reader
	io.Closer
}

func openNative(path string) (io.ReadCloser, error) {
	return openNativeFormat(path, archiveFormat(path))
}

func openNativeFormat(path, format string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	switch format {
	case "lz4", "tar.lz4":
		return nativeReader{Reader: lz4.NewReader(f), Closer: f}, nil
	case "br", "tar.br":
		return nativeReader{Reader: brotli.NewReader(f), Closer: f}, nil
	case "zst":
		zr, err := zstd.NewReader(f)
		if err != nil {
			_ = f.Close()
			return nil, err
		}
		return nativeReader{Reader: zr, Closer: closerFunc(func() error {
			zr.Close()
			return f.Close()
		})}, nil
	default:
		_ = f.Close()
		return nil, apperrUnsupported()
	}
}

type closerFunc func() error

func (f closerFunc) Close() error { return f() }

func isNativeTar(format string) bool {
	return format == "tar.lz4" || format == "tar.br"
}

func listNativeTar(archive string) (ListResult, error) {
	rc, err := openNativeFormat(archive, archiveFormat(archive))
	if err != nil {
		return ListResult{}, apperrCorrupt()
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	entries := make([]Entry, 0)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return ListResult{}, withDetail(apperrCorrupt(), err.Error())
		}
		name := strings.TrimSuffix(hdr.Name, "/")
		if name == "" {
			continue
		}
		entries = append(entries, Entry{
			NameRaw:  []byte(name),
			IsDir:    hdr.Typeflag == tar.TypeDir,
			Size:     hdr.Size,
			Modified: hdr.ModTime.UTC().Format(time.RFC3339),
		})
	}
	return decodeNames(entries, archive), nil
}

func testNativeTar(ctx context.Context, archive, format string) error {
	rc, err := openNativeFormat(archive, format)
	if err != nil {
		return apperrCorrupt()
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	for {
		if _, err := tr.Next(); err == io.EOF {
			return nil
		} else if err != nil {
			if ctx.Err() != nil {
				return apperrCancelled()
			}
			return withDetail(apperrCorrupt(), err.Error())
		}
		if _, err := copyWithContext(ctx, io.Discard, tr); err != nil {
			if ctx.Err() != nil {
				return apperrCancelled()
			}
			return withDetail(apperrCorrupt(), err.Error())
		}
	}
}

func extractNativeTar(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	if err := os.MkdirAll(req.Dest, 0o700); err != nil {
		return apperrDestNotWritable()
	}
	rc, err := openNativeFormat(req.Archive, archiveFormat(req.Archive))
	if err != nil {
		return apperrCorrupt()
	}
	defer rc.Close()
	tr := tar.NewReader(rc)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			if ctx.Err() != nil {
				return apperrCancelled()
			}
			return withDetail(apperrCorrupt(), err.Error())
		}
		if ctx.Err() != nil {
			return apperrCancelled()
		}
		target, ok := tarTarget(req.Dest, hdr.Name)
		if !ok {
			slog.Warn("跳过越界的 tar 条目", "archive", filepath.Base(req.Archive), "name", hdr.Name)
			continue
		}
		switch hdr.Typeflag {
		case tar.TypeDir:
			if err := os.MkdirAll(target, 0o700); err != nil {
				return apperrDestNotWritable()
			}
		case tar.TypeReg:
			if err := writeTarFile(ctx, target, hdr, tr); err != nil {
				return err
			}
		default:
			// 符号链接与硬链接不落地：避免后续条目借链接写到目标目录之外。
			slog.Warn("跳过不支持的 tar 条目类型", "name", hdr.Name, "type", hdr.Typeflag)
		}
	}
	if onProgress != nil {
		onProgress(Progress{Percent: 100})
	}
	return nil
}

func writeTarFile(ctx context.Context, target string, hdr *tar.Header, r io.Reader) error {
	if err := os.MkdirAll(filepath.Dir(target), 0o700); err != nil {
		return apperrDestNotWritable()
	}
	mode := hdr.FileInfo().Mode().Perm()
	if mode == 0 {
		mode = 0o644
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, mode)
	if err != nil {
		return apperrDestNotWritable()
	}
	_, copyErr := copyWithContext(ctx, f, r)
	closeErr := f.Close()
	if copyErr != nil {
		if ctx.Err() != nil {
			return apperrCancelled()
		}
		return withDetail(apperrCorrupt(), copyErr.Error())
	}
	if closeErr != nil {
		return apperrDestNotWritable()
	}
	_ = os.Chtimes(target, hdr.ModTime, hdr.ModTime)
	return nil
}

// tarTarget 拒绝绝对路径与 .. 越界条目。
func tarTarget(dest, name string) (string, bool) {
	if strings.ContainsRune(name, 0) {
		return "", false
	}
	rel := filepath.Clean(filepath.FromSlash(name))
	if rel == "." {
		return dest, true
	}
	if filepath.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return "", false
	}
	target := filepath.Join(dest, rel)
	if target != dest && !strings.HasPrefix(target, dest+string(filepath.Separator)) {
		return "", false
	}
	return target, true
}

func nativeOutputName(archive string) string {
	base := filepath.Base(archive)
	lower := strings.ToLower(base)
	for _, ext := range []string{".lz4", ".br", ".zst"} {
		if strings.HasSuffix(lower, ext) {
			name := base[:len(base)-len(ext)]
			if name == "" || name == "." || name == ".." {
				return "output"
			}
			return name
		}
	}
	return ""
}

func uniquePath(path string) string {
	if _, err := os.Lstat(path); os.IsNotExist(err) {
		return path
	}
	ext := filepath.Ext(path)
	base := strings.TrimSuffix(path, ext)
	for i := 1; i < 10000; i++ {
		candidate := base + " (" + strconv.Itoa(i) + ")" + ext
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate
		}
	}
	return path
}

func copyWithContext(ctx context.Context, dst io.Writer, src io.Reader) (int64, error) {
	buf := make([]byte, 128<<10)
	var written int64
	for {
		if err := ctx.Err(); err != nil {
			return written, err
		}
		nr, er := src.Read(buf)
		if nr > 0 {
			nw, ew := dst.Write(buf[:nr])
			written += int64(nw)
			if ew != nil {
				return written, ew
			}
		}
		if er == io.EOF {
			return written, nil
		}
		if er != nil {
			return written, er
		}
	}
}
