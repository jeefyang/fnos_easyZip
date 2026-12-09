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
	"strconv"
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
	JobID      string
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
	Dest string
	// Part 是本次使用的半成品路径，成功后已不存在。
	Part string
}

// Compress 执行一次压缩：复核授权 → 去重目标 → 写 <目标>.easyzip-part →
// 可选完整性测试 → 原子 rename 到最终名。失败或取消只删本次半成品。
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
	if err := os.Remove(part); err != nil && !os.IsNotExist(err) {
		return res, apperr.New(apperr.CodeDestNotWritable, "无法清理上次的半成品", "检查目标目录权限")
	}
	res.Part = part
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
		removePart(part)
		return res, err
	}
	if _, statErr := os.Stat(part); statErr != nil {
		return res, apperr.New(apperr.CodeInternal, "压缩完成但没有产物", "反馈诊断信息")
	}
	if req.TestAfter {
		if err := s.Engine.Test(ctx, engine.TestRequest{Archive: part, Password: req.Password, Format: req.Format}); err != nil {
			removePart(part)
			return res, err
		}
	}
	target, err := renameUnique(part, final)
	if err != nil {
		removePart(part)
		return res, err
	}
	res.Dest = target
	return res, nil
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
	ext := filepath.Ext(dest)
	base := strings.TrimSuffix(dest, ext)
	for i := 1; i < 10000; i++ {
		candidate := base + " (" + strconv.Itoa(i+1) + ")" + ext
		if _, err := os.Lstat(candidate); os.IsNotExist(err) {
			return candidate, nil
		} else if err != nil {
			return "", apperr.New(apperr.CodeDestNotWritable, "无法检查输出路径", "检查目标目录权限")
		}
	}
	return "", apperr.New(apperr.CodeDestNotWritable, "目标目录中存在过多同名文件", "换个输出文件名")
}

// renameUnique 把半成品原子改名到最终路径；目标在这一瞬间被占用时换下一个序号，
// 返回实际落名。
func renameUnique(part, final string) (string, error) {
	for i := 0; i < 10000; i++ {
		target := final
		if i > 0 {
			ext := filepath.Ext(final)
			base := strings.TrimSuffix(final, ext)
			target = fmt.Sprintf("%s (%d)%s", base, i+1, ext)
		}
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

func removePart(part string) {
	if err := os.Remove(part); err != nil && !os.IsNotExist(err) {
		slog.Warn("清理压缩半成品失败", "part", part, "err", err)
	}
}
