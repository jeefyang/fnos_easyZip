package engine

import (
	"context"
	"strings"
)

// unrarEngine 是 RAR 的参考实现，RAR4 优先用它；RAR5 只在 7zz 失败时兜底。
type unrarEngine struct {
	base engineBase
}

func (u *unrarEngine) Kind() Kind { return KindUnrar }

func (u *unrarEngine) List(ctx context.Context, req ListRequest) (ListResult, error) {
	res, err := u.base.run(ctx, runSpec{
		args:        unrarListArgs(req.Archive),
		password:    req.Password,
		captureFull: true,
	})
	if err != nil {
		return ListResult{}, err
	}
	if res.exitCode != 0 {
		return ListResult{}, classifyEngine(res, req.Password, req.Archive)
	}
	entries := parseUnrarBareList(res.stdout)
	return decodeNames(entries, req.Archive), nil
}

func (u *unrarEngine) Test(ctx context.Context, req TestRequest) error {
	res, err := u.base.run(ctx, runSpec{
		args:     unrarTestArgs(req.Archive, req.Entries),
		password: req.Password,
	})
	if err != nil {
		return err
	}
	if res.exitCode != 0 {
		return classifyEngine(res, req.Password, req.Archive)
	}
	return nil
}

func (u *unrarEngine) Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	res, err := u.base.run(ctx, runSpec{
		args:       unrarExtractArgs(req),
		password:   req.Password,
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

func (u *unrarEngine) Compress(context.Context, CompressRequest, func(Progress)) error {
	return apperrUnsupported()
}

// parseUnrarBareList 解析 unrar lb：每行一个名字，目录以 / 或 \ 结尾。
func parseUnrarBareList(out string) []Entry {
	var entries []Entry
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSuffix(line, "\r")
		if line == "" {
			continue
		}
		isDir := strings.HasSuffix(line, "/") || strings.HasSuffix(line, "\\")
		name := line
		if isDir {
			name = strings.TrimRight(name, "/\\")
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
