package engine

import (
	"context"
	"strings"
)

// bsdtarEngine 是 libarchive 的 CLI：唯一能一步解 tar.zst/tar.lz4 的引擎，
// 也是 tar.zst/tar.lz4 的写出方。加密包不得交给它（会先落 0 字节文件）。
type bsdtarEngine struct {
	base engineBase
}

func (b *bsdtarEngine) Kind() Kind { return KindBsdtar }

func (b *bsdtarEngine) List(ctx context.Context, req ListRequest) (ListResult, error) {
	res, err := b.base.run(ctx, runSpec{
		args:        bsdtarListArgs(req.Archive),
		captureFull: true,
	})
	if err != nil {
		return ListResult{}, err
	}
	if res.exitCode != 0 {
		return ListResult{}, classifyEngine(res, req.Password, req.Archive)
	}
	return decodeNames(parseBsdtarList(res.stdout), req.Archive), nil
}

func (b *bsdtarEngine) Test(ctx context.Context, req TestRequest) error {
	res, err := b.base.run(ctx, runSpec{
		args:          bsdtarTestArgs(req.Archive),
		discardStdout: true,
	})
	if err != nil {
		return err
	}
	if res.exitCode != 0 {
		return classifyEngine(res, req.Password, req.Archive)
	}
	return nil
}

func (b *bsdtarEngine) Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	res, err := b.base.run(ctx, runSpec{
		args:       bsdtarExtractArgs(req),
		onProgress: onProgress,
	})
	if err != nil {
		return err
	}
	if res.exitCode != 0 {
		return classifyEngine(res, req.Password, req.Archive)
	}
	return nil
}

func (b *bsdtarEngine) Compress(ctx context.Context, req CompressRequest, onProgress func(Progress)) error {
	args, err := bsdtarCompressArgs(req)
	if err != nil {
		return err
	}
	res, err := b.base.run(ctx, runSpec{
		args:       args,
		onProgress: onProgress,
		dir:        req.WorkDir,
	})
	if err != nil {
		return err
	}
	if res.exitCode != 0 {
		return classifyEngine(res, "", req.Dest)
	}
	return nil
}

// parseBsdtarList 解析 bsdtar -t 的输出：每行一个路径，目录以 / 结尾。
func parseBsdtarList(out string) []Entry {
	var entries []Entry
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		isDir := strings.HasSuffix(line, "/")
		name := line
		if isDir {
			name = strings.TrimSuffix(name, "/")
			if name == "" {
				continue
			}
		}
		entries = append(entries, Entry{
			NameRaw: []byte(name),
			IsDir:   isDir,
		})
	}
	return entries
}
