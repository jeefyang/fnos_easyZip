package engine

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/andybalholm/brotli"
	"github.com/pierrec/lz4/v4"
)

// nativeEngine 处理 7zz/libarchive 都不便处理的裸流：lz4、br。
// 只做单文件解压；列包结果是一个按去掉后缀命名的条目。
type nativeEngine struct{}

func (n *nativeEngine) Kind() Kind { return KindNative }

func (n *nativeEngine) List(_ context.Context, req ListRequest) (ListResult, error) {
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
	rc, err := openNative(req.Archive)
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

func (n *nativeEngine) Compress(context.Context, CompressRequest, func(Progress)) error {
	return apperrUnsupported()
}

type nativeReader struct {
	io.Reader
	io.Closer
}

func openNative(path string) (io.ReadCloser, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	switch strings.ToLower(filepath.Ext(path)) {
	case ".lz4":
		return nativeReader{Reader: lz4.NewReader(f), Closer: f}, nil
	case ".br":
		return nativeReader{Reader: brotli.NewReader(f), Closer: f}, nil
	default:
		_ = f.Close()
		return nil, apperrUnsupported()
	}
}

func nativeOutputName(archive string) string {
	base := filepath.Base(archive)
	lower := strings.ToLower(base)
	for _, ext := range []string{".lz4", ".br"} {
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
