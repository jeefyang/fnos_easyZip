// Package compress 实现单作业压缩：授权复核、目标去重、半成品与落名。
//
// 与 extract 对称：本包不持有队列、不写任务元数据；任务层通过 OnPrepare
// 记下半成品路径，供取消与重启恢复清理（SPEC §7.3、§15 C9）。
package compress

import (
	"context"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/engine"
)

// Engine 是压缩所需的最小引擎接口，便于测试替换 *engine.Manager。
type Engine interface {
	Compress(ctx context.Context, req engine.CompressRequest, onProgress func(engine.Progress)) error
	Test(ctx context.Context, req engine.TestRequest) error
}

// Service 执行单作业压缩；自身不持有可变状态，可并发调用。
type Service struct {
	Engine Engine
	Access *authz.Authorizer
}

// New 创建压缩服务。
func New(eng Engine, access *authz.Authorizer) *Service {
	return &Service{Engine: eng, Access: access}
}

// Request 是一次压缩请求。Dest 是用户期望的完整输出路径。
type Request struct {
	UID        int
	Sources    []string
	Dest       string
	Format     string
	Level      int
	Password   string
	SplitSize  string
	Method     string
	Solid      *bool
	Dictionary string
	TestAfter  bool
	// DeleteSource 首版固定 false；true 由任务层在入队时拒绝。
	DeleteSource bool
	OnProgress   func(engine.Progress)
	// OnPrepare 在真正写半成品前收到其路径，供任务层落盘用于恢复清理。
	OnPrepare func(part string)
}

// Result 是一次压缩的结果。
type Result struct {
	// Dest 是最终落名；目标已存在时自动加 (2)、(3)…（SPEC §4④）。
	// 分卷时是首卷路径（<目标>.001）。
	Dest string
}

// Compress 执行一次压缩：复核授权 → 去重目标 → 写 <目标>.easyzip-part →
// 可选完整性测试 → 原子 rename 到最终名。失败或取消只删本次半成品。
// 分卷时 7zz 产出 <半成品>.001、.002…，落名时逐个改名到 <目标>.001…。
func (s *Service) Compress(ctx context.Context, req Request) (Result, error) {
	var res Result
	if s == nil || s.Engine == nil {
		return res, apperr.New(apperr.CodeInternal, "压缩服务未配置", "反馈诊断信息")
	}
	if req.DeleteSource {
		return res, apperr.New(apperr.CodeInvalidRequest, "首版不支持压缩后删除源", "保留源文件")
	}
	if len(req.Sources) == 0 {
		return res, apperr.New(apperr.CodeInvalidRequest, "至少选择一个来源", "选择文件或文件夹")
	}
	dest := strings.TrimSpace(req.Dest)
	if !filepath.IsAbs(dest) {
		return res, apperr.New(apperr.CodeInvalidRequest, "输出路径必须是绝对路径", "选择一个已授权目录")
	}
	if err := s.authorize(ctx, req.UID, req.Sources, filepath.Dir(dest)); err != nil {
		return res, err
	}

	final, err := uniqueDest(dest)
	if err != nil {
		return res, err
	}
	part := final + ".easyzip-part"
	// 上一次异常退出可能留下同名半成品；7zz 会往已有包里追加，必须先清掉。
	RemovePart(part)
	if req.OnPrepare != nil {
		req.OnPrepare(part)
	}

	err = s.Engine.Compress(ctx, engine.CompressRequest{
		Sources:    req.Sources,
		Dest:       part,
		Format:     req.Format,
		Password:   req.Password,
		SplitSize:  req.SplitSize,
		Level:      req.Level,
		Method:     req.Method,
		Solid:      req.Solid,
		Dictionary: req.Dictionary,
	}, req.OnProgress)
	if err != nil {
		RemovePart(part)
		return res, err
	}

	if req.SplitSize != "" {
		vols := partVolumes(part)
		if len(vols) > 0 {
			if req.TestAfter {
				if err := s.test(ctx, vols[0], req); err != nil {
					RemovePart(part)
					return res, err
				}
			}
			targets, err := renameVolumes(part, vols, final)
			if err != nil {
				RemovePart(part)
				return res, err
			}
			return s.landed(ctx, targets)
		}
		// 体积小于分卷大小时引擎可能直接产出单个文件，按不分卷处理。
	}
	if _, statErr := os.Stat(part); statErr != nil {
		RemovePart(part)
		return res, apperr.New(apperr.CodeInternal, "压缩完成但没有产物", "反馈诊断信息")
	}
	if req.TestAfter {
		if err := s.test(ctx, part, req); err != nil {
			RemovePart(part)
			return res, err
		}
	}
	target, err := renameUnique(part, final)
	if err != nil {
		RemovePart(part)
		return res, err
	}
	return s.landed(ctx, []string{target})
}

// landed 在落名后检查取消：取消到达得比 rename 更晚时，删掉本次产物，
// 保证「取消只删本次产物」且不留半份结果（SPEC §15 C9）。
func (s *Service) landed(ctx context.Context, paths []string) (Result, error) {
	var res Result
	if ctx.Err() != nil {
		for _, p := range paths {
			_ = os.Remove(p)
		}
		return res, apperr.New(apperr.CodeJobCancelled, "任务已取消", "重新入队即可")
	}
	res.Dest = paths[0]
	return res, nil
}

func (s *Service) test(ctx context.Context, archive string, req Request) error {
	if req.OnProgress != nil {
		// 测试阶段没有确定进度：清掉压缩百分比，让 UI 显示不确定进度。
		req.OnProgress(engine.Progress{Percent: -1})
	}
	return s.Engine.Test(ctx, engine.TestRequest{
		Archive:    archive,
		Password:   req.Password,
		Format:     req.Format,
		OnProgress: req.OnProgress,
	})
}

// partVolumes 返回 7zz 产出的卷文件；半成品本身存在表示这次没有分卷。
func partVolumes(part string) []string {
	if _, err := os.Stat(part); err == nil {
		return nil
	}
	return partVolumePaths(part)
}

// partVolumePaths 只认「半成品名.纯数字」的分卷，避免误删同前缀的其它文件。
func partVolumePaths(part string) []string {
	matches, err := filepath.Glob(part + ".*")
	if err != nil {
		return nil
	}
	vols := make([]string, 0, len(matches))
	for _, m := range matches {
		suffix := strings.TrimPrefix(m, part+".")
		if suffix == "" {
			continue
		}
		digits := true
		for i := 0; i < len(suffix); i++ {
			if suffix[i] < '0' || suffix[i] > '9' {
				digits = false
				break
			}
		}
		if digits {
			vols = append(vols, m)
		}
	}
	sort.Strings(vols)
	return vols
}

func (s *Service) authorize(ctx context.Context, uid int, sources []string, destDir string) error {
	if s.Access == nil {
		return apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	results, err := s.Access.CheckPaths(ctx, uid, authz.OpRead, sources...)
	if err != nil {
		return err
	}
	if len(results) != len(sources) {
		return apperr.New(apperr.CodeInternal, "压缩源授权结果不完整", "反馈诊断信息")
	}
	for i := range results {
		if results[i].Err != nil {
			return results[i].Err
		}
	}
	real, err := s.Access.Check(ctx, uid, authz.OpWrite, destDir)
	if err != nil {
		return err
	}
	if len(real) != 1 {
		return apperr.New(apperr.CodeInternal, "输出目录解析异常", "反馈诊断信息")
	}
	st, statErr := os.Stat(real[0])
	if statErr != nil || !st.IsDir() {
		return apperr.New(apperr.CodeDestNotWritable, "输出目录不可写", "检查目标目录权限或磁盘状态")
	}
	return nil
}

// uniqueDest 在目标已存在时按 X (2)、X (3)… 加序号，保留扩展名。
func uniqueDest(dest string) (string, error) {
	if _, err := os.Lstat(dest); os.IsNotExist(err) {
		return dest, nil
	} else if err != nil {
		return "", apperr.New(apperr.CodeDestNotWritable, "无法检查输出路径", "检查目标目录权限")
	}
	for i := 2; i < 10000; i++ {
		candidate := numberedPath(dest, i)
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, nil
		} else if err != nil {
			return "", apperr.New(apperr.CodeDestNotWritable, "无法检查输出路径", "检查目标目录权限")
		}
	}
	return "", apperr.New(apperr.CodeDestNotWritable, "目标目录中存在过多同名文件", "换个输出文件名")
}

// numberedPath 返回第 n 个候选名：n=1 是原名，之后是「主干 (n)扩展名」。
func numberedPath(path string, n int) string {
	if n <= 1 {
		return path
	}
	ext := filepath.Ext(path)
	return fmt.Sprintf("%s (%d)%s", strings.TrimSuffix(path, ext), n, ext)
}

// renameUnique 把半成品原子改名到最终路径；目标在这一瞬间被占用时换下一个序号，
// 返回实际落名。
func renameUnique(part, final string) (string, error) {
	for i := 1; i < 10000; i++ {
		target := numberedPath(final, i)
		if _, err := os.Lstat(target); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return "", apperr.New(apperr.CodeDestNotWritable, "无法检查输出路径", "检查目标目录权限")
		}
		if err := os.Rename(part, target); err != nil {
			if _, statErr := os.Lstat(target); statErr == nil {
				continue
			}
			return "", apperr.New(apperr.CodeDestNotWritable, "无法落名压缩结果", "检查目标目录权限或磁盘状态")
		}
		return target, nil
	}
	return "", apperr.New(apperr.CodeDestNotWritable, "目标目录中存在过多同名文件", "换个输出文件名")
}

// renameVolumes 把 <半成品>.001… 逐个改名到 <目标>.001…；任一目标已被占用时
// 换下一个主干序号。中途失败会删掉本次已改名的文件，避免留下半套分卷。
func renameVolumes(part string, vols []string, final string) ([]string, error) {
	for i := 1; i < 10000; i++ {
		base := numberedPath(final, i)
		targets := make([]string, len(vols))
		conflict := false
		for k, v := range vols {
			targets[k] = base + strings.TrimPrefix(v, part)
			if _, err := os.Lstat(targets[k]); err == nil {
				conflict = true
				break
			} else if !os.IsNotExist(err) {
				return nil, apperr.New(apperr.CodeDestNotWritable, "无法检查输出路径", "检查目标目录权限")
			}
		}
		if conflict {
			continue
		}
		for k := range vols {
			if err := os.Rename(vols[k], targets[k]); err != nil {
				for j := 0; j < k; j++ {
					_ = os.Remove(targets[j])
				}
				return nil, apperr.New(apperr.CodeDestNotWritable, "无法落名分卷压缩结果", "检查目标目录权限或磁盘状态")
			}
		}
		return targets, nil
	}
	return nil, apperr.New(apperr.CodeDestNotWritable, "目标目录中存在过多同名文件", "换个输出文件名")
}

// RemovePart 删除本次压缩的半成品及其分卷（<半成品>.001…）。
func RemovePart(part string) {
	removeIfExists(part)
	for _, v := range partVolumePaths(part) {
		removeIfExists(v)
	}
}

// PartSize 报告半成品当前大小（分卷为各卷之和），供看门狗采样进度。
func PartSize(part string) int64 {
	var n int64
	if fi, err := os.Stat(part); err == nil {
		n = fi.Size()
	}
	for _, v := range partVolumePaths(part) {
		if fi, err := os.Stat(v); err == nil {
			n += fi.Size()
		}
	}
	return n
}

func removeIfExists(path string) {
	if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
		slog.Warn("清理压缩半成品失败", "path", path, "err", err)
	}
}
