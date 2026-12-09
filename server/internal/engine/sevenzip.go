package engine

import (
	"context"
	"easyzip/internal/apperr"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// sevenZip 调用随包的 7zz/7zzs。7zz 是格式覆盖最宽的引擎：
// 7z/zip/tar 家族、裸压缩流、多卷、以及 RAR 的兜底。
type sevenZip struct {
	base engineBase
}

func (s *sevenZip) Kind() Kind { return Kind7zz }

func (s *sevenZip) List(ctx context.Context, req ListRequest) (ListResult, error) {
	entries, err := s.listOnce(ctx, req.Archive, req.Password)
	if err != nil {
		return ListResult{}, err
	}
	if !needsTarUnwrap(req.Archive) || !singleTarEntry(entries) {
		return decodeNames(entries, req.Archive), nil
	}
	stage, inner, err := s.unwrap(ctx, req.Archive, req.Password, "", nil)
	if err != nil {
		return ListResult{}, err
	}
	defer os.RemoveAll(stage)
	innerEntries, err := s.listOnce(ctx, inner, req.Password)
	if err != nil {
		return ListResult{}, err
	}
	return decodeNames(innerEntries, req.Archive), nil
}

func (s *sevenZip) Test(ctx context.Context, req TestRequest) error {
	if needsTarUnwrap(req.Archive) {
		stage, inner, err := s.unwrap(ctx, req.Archive, req.Password, "", nil)
		if err != nil {
			return err
		}
		defer os.RemoveAll(stage)
		return s.testOnce(ctx, inner, req.Password, req.Entries, req.OnProgress)
	}
	return s.testOnce(ctx, req.Archive, req.Password, req.Entries, req.OnProgress)
}

func (s *sevenZip) Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	if !needsTarUnwrap(req.Archive) {
		return s.extractOnce(ctx, req, onProgress)
	}
	stage, inner, err := s.unwrap(ctx, req.Archive, req.Password, req.Dest, mapProgress(onProgress, 0, 50))
	if err != nil {
		return err
	}
	defer os.RemoveAll(stage)
	innerReq := req
	innerReq.Archive = inner
	return s.extractOnce(ctx, innerReq, mapProgress(onProgress, 50, 100))
}

func (s *sevenZip) listOnce(ctx context.Context, archive, password string) ([]Entry, error) {
	res, err := s.base.run(ctx, runSpec{
		args:        sevenZipListArgs(archive),
		password:    password,
		captureFull: true,
	})
	if err != nil {
		return nil, err
	}
	if res.exitCode != 0 {
		return nil, classifyEngine(res, password, archive)
	}
	entries, perr := parseSevenZipSlt(res.stdout)
	if perr != nil {
		return nil, withDetail(apperrCorrupt(), tailDetail(res.stdout))
	}
	return entries, nil
}

func (s *sevenZip) testOnce(ctx context.Context, archive, password string, entries []string, onProgress func(Progress)) error {
	res, err := s.base.run(ctx, runSpec{
		args:       sevenZipTestArgs(archive, entries),
		password:   password,
		onProgress: onProgress,
	})
	if err != nil {
		return err
	}
	if res.exitCode != 0 {
		return classifyEngine(res, password, archive)
	}
	return nil
}

func (s *sevenZip) extractOnce(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	res, err := s.base.run(ctx, runSpec{
		args:       sevenZipExtractArgs(req),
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

// unwrap 解掉 tar.gz/.tar.bz2/.tar.xz 的外层，返回临时目录与内层 tar 路径。
// stageParent 为空时使用系统临时目录；解压时传入目标目录，保证中间文件与结果同盘。
func (s *sevenZip) unwrap(ctx context.Context, archive, password, stageParent string, onProgress func(Progress)) (string, string, error) {
	stage, err := os.MkdirTemp(stageParent, ".easyzip-tar-")
	if err != nil {
		return "", "", apperr.New(apperr.CodeDestNotWritable, "无法创建临时目录", "检查目标目录权限或磁盘空间")
	}
	req := ExtractRequest{Archive: archive, Dest: stage, Password: password}
	res, err := s.base.run(ctx, runSpec{
		args:       sevenZipExtractArgs(req),
		password:   password,
		onProgress: onProgress,
	})
	if err != nil {
		os.RemoveAll(stage)
		return "", "", err
	}
	if res.exitCode != 0 {
		os.RemoveAll(stage)
		return "", "", classifyEngine(res, password, archive)
	}
	inner, err := findInnerTar(stage)
	if err != nil {
		os.RemoveAll(stage)
		return "", "", err
	}
	return stage, inner, nil
}

func findInnerTar(dir string) (string, error) {
	des, err := os.ReadDir(dir)
	if err != nil {
		return "", withDetail(apperrCorrupt(), err.Error())
	}
	var files []string
	for _, de := range des {
		if de.IsDir() {
			continue
		}
		files = append(files, filepath.Join(dir, de.Name()))
	}
	for _, f := range files {
		if strings.EqualFold(filepath.Ext(f), ".tar") {
			return f, nil
		}
	}
	if len(files) == 1 {
		return files[0], nil
	}
	return "", withDetail(apperrCorrupt(), "外层压缩包里没有找到可识别的 tar 文件")
}

func needsTarUnwrap(archive string) bool {
	lower := strings.ToLower(filepath.Base(archive))
	for _, suffix := range []string{".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tbz", ".tar.xz", ".txz"} {
		if strings.HasSuffix(lower, suffix) {
			return true
		}
	}
	return false
}

func singleTarEntry(entries []Entry) bool {
	return len(entries) == 1 && !entries[0].IsDir && strings.EqualFold(filepath.Ext(string(entries[0].NameRaw)), ".tar")
}

func mapProgress(cb func(Progress), lo, hi float64) func(Progress) {
	if cb == nil {
		return nil
	}
	return func(p Progress) {
		if p.Percent >= 0 {
			p.Percent = lo + (hi-lo)*p.Percent/100
		}
		cb(p)
	}
}

func (s *sevenZip) Compress(ctx context.Context, req CompressRequest, onProgress func(Progress)) error {
	args, err := sevenZipCompressArgs(req)
	if err != nil {
		return err
	}
	res, err := s.base.run(ctx, runSpec{
		args:       args,
		password:   req.Password,
		onProgress: onProgress,
		dir:        req.WorkDir,
	})
	if err != nil {
		return err
	}
	if res.exitCode != 0 {
		return classifyEngine(res, req.Password, req.Dest)
	}
	return nil
}

// parseSevenZipSlt 解析 7zz l -slt 的输出。归档自身属性块没有 Size/Folder，
// 带 Type = 的块被跳过；条目块以空行分隔。
func parseSevenZipSlt(out string) ([]Entry, error) {
	lines := strings.Split(out, "\n")
	var blocks [][]string
	var cur []string
	started := false
	sawSeparator := false
	flush := func() {
		if len(cur) > 0 {
			blocks = append(blocks, cur)
			cur = nil
		}
	}
	for _, line := range lines {
		line = strings.TrimSuffix(line, "\r")
		if isDashLine(line) {
			started = true
			sawSeparator = true
			flush()
			continue
		}
		if !started {
			continue
		}
		if strings.TrimSpace(line) == "" {
			flush()
			continue
		}
		cur = append(cur, line)
	}
	flush()

	// 个别版本没有分隔线：退回解析所有 Path 块，并过滤归档属性块。
	if !sawSeparator {
		blocks = blocks[:0]
		cur = nil
		for _, line := range lines {
			line = strings.TrimSuffix(line, "\r")
			if strings.TrimSpace(line) == "" {
				if len(cur) > 0 {
					blocks = append(blocks, cur)
					cur = nil
				}
				continue
			}
			cur = append(cur, line)
		}
		if len(cur) > 0 {
			blocks = append(blocks, cur)
		}
	}

	var entries []Entry
	for _, b := range blocks {
		fields := map[string]string{}
		hasType := false
		for _, line := range b {
			key, val, ok := strings.Cut(line, " = ")
			if !ok {
				continue
			}
			if key == "Type" {
				hasType = true
			}
			if _, exists := fields[key]; !exists {
				fields[key] = val
			}
		}
		if hasType {
			continue
		}
		path, ok := fields["Path"]
		if !ok || path == "" {
			continue
		}
		raw := sevenZipName(path)
		e := Entry{
			NameRaw:    raw,
			IsDir:      fields["Folder"] == "+" || strings.HasPrefix(fields["Attributes"], "D"),
			Size:       parseInt64(fields["Size"]),
			PackedSize: parseInt64(fields["Packed Size"]),
			Modified:   fields["Modified"],
			Encrypted:  fields["Encrypted"] == "+",
			CRC:        fields["CRC"],
		}
		entries = append(entries, e)
	}
	return entries, nil
}

func isDashLine(line string) bool {
	t := strings.TrimSpace(line)
	if len(t) < 10 {
		return false
	}
	for i := 0; i < len(t); i++ {
		if t[i] != '-' {
			return false
		}
	}
	return true
}

func parseInt64(s string) int64 {
	s = strings.TrimSpace(s)
	if s == "" {
		return 0
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0
	}
	return n
}
