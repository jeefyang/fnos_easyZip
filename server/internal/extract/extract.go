// Package extract 实现单包解压的 R1/R3/R4/R6/R7 流水线：
// 分卷归组 → 空间预检 → 临时目录解压 → 智能落位 → 删源。
//
// 本包不持有任务队列、不写任务元数据、不暴露 HTTP；这些由 T8 的 job 层
// 调用本包完成。阶段通过 OnPhase 回调交给调用方落盘（ADR-0006）。
package extract

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"log/slog"
	"math"
	"os"
	"path/filepath"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/codepage"
	"easyzip/internal/disk"
	"easyzip/internal/engine"
	"easyzip/internal/paths"
)

// Phase 是单包解压的阶段，与 SPEC §8.2 的 phase 同名。
type Phase string

const (
	PhaseExtracting Phase = "extracting"
	PhaseExtracted  Phase = "extracted"
	PhaseLanding    Phase = "landing"
	PhaseLanded     Phase = "landed"
	PhaseDeleting   Phase = "deleting"
)

// Warning 是任务完成后的非致命问题，对应 SPEC §6.9 / §8.1 的 warnings。
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Path    string `json:"path,omitempty"`
}

// 告警码。它们是 done 任务的 warnings[]，不是 failed 的 error.code。
const (
	WarningSourceKeptNoFiles       = "SOURCE_KEPT_NO_FILES"
	WarningSourceDeleteDenied      = "SOURCE_DELETE_DENIED"
	WarningSourceDeleteSkipped     = "SOURCE_DELETE_SKIPPED"
	WarningSourceDeletePartial     = "SOURCE_DELETE_PARTIAL"
	WarningSourceDeleteIncomplete  = "SOURCE_DELETE_INCOMPLETE"
	WarningSourceDeleteInterrupted = "SOURCE_DELETE_INTERRUPTED"
	WarningJunkRemoveFailed        = "JUNK_REMOVE_FAILED"
	WarningTempCleanupFailed       = "TEMP_CLEANUP_FAILED"
	WarningEncodingFixFailed       = "ENCODING_FIX_FAILED"
)

// Result 是一次单包解压的结果。
type Result struct {
	JobID       string    `json:"jobId"`
	Target      string    `json:"target,omitempty"`
	PackageName string    `json:"packageName"`
	Smart       bool      `json:"smart"`
	SingleRoot  bool      `json:"singleRoot"`
	Files       int64     `json:"files"`
	Volumes     []string  `json:"volumes,omitempty"`
	Deleted     []string  `json:"deleted,omitempty"`
	Warnings    []Warning `json:"warnings,omitempty"`
	// Encoding 是本次判定出的编码；EncodingFixed 是实际改名条数。
	Encoding      string `json:"encoding,omitempty"`
	EncodingFixed int    `json:"encodingFixed,omitempty"`
}

// Request 是一次单包解压请求。零值语义：智能解压开、不删源、目标目录
// 默认为压缩包所在目录。
type Request struct {
	JobID    string
	UID      int
	Source   string // 用户选中的文件，可以是卷组中的任意一卷
	DestDir  string // 目标目录 <base>；空串表示压缩包所在目录
	Password string // 本次任务的显式密码；密码库试库由 T9 负责
	// Encoding 是手动指定的文件名编码；空串或 auto 表示自动检测（SPEC §6.7）。
	Encoding     string
	DisableSmart bool
	DeleteSource bool
	// Group 是入队时的卷组快照。非空时直接使用，保证删源核对的是入队时
	// 的成员与 dev/ino/size/mtime；为空时在本包内重新 Analyze。
	Group      *Group
	OnProgress func(engine.Progress)
	OnPhase    func(Phase)
	// OnTarget 在落位 rename 前收到确切目标路径与源 dev/ino。任务层据此
	// 落盘最终路径和身份，供崩溃恢复判断落位是否真的完成。
	OnTarget func(target string, dev, ino uint64, hasID bool)
	// OnDeleted 在每成功删除一个源文件后收到其路径，供任务层逐条落盘。
	OnDeleted func(string)
}

// Engine 是解压所需的最小引擎接口，便于测试替换 *engine.Manager。
type Engine interface {
	List(ctx context.Context, req engine.ListRequest) (engine.ListResult, error)
	Extract(ctx context.Context, req engine.ExtractRequest, onProgress func(engine.Progress)) error
}

// Service 执行单包解压。可被多个任务并发调用；自身不持有可变状态。
type Service struct {
	Engine    Engine
	Access    *authz.Authorizer
	FreeBytes func(string) (uint64, error)
}

// New 创建解压服务。FreeBytes 默认使用 internal/disk。
func New(eng Engine, access *authz.Authorizer) *Service {
	return &Service{Engine: eng, Access: access, FreeBytes: disk.FreeBytes}
}

// Extract 执行一次完整的单包解压。
func (s *Service) Extract(ctx context.Context, req Request) (Result, error) {
	res := Result{Smart: !req.DisableSmart}
	if s == nil || s.Engine == nil {
		return res, apperr.New(apperr.CodeInternal, "解压服务未配置", "反馈诊断信息")
	}
	jobID, err := normalizeJobID(req.JobID)
	if err != nil {
		return res, err
	}
	res.JobID = jobID

	group, err := s.groupFor(ctx, req)
	if err != nil {
		return res, err
	}
	res.PackageName = group.PackageName
	res.Volumes = append([]string(nil), group.Members...)

	base, err := s.resolveBase(ctx, req.UID, req.DestDir, group)
	if err != nil {
		return res, err
	}

	encrypted, err := s.precheck(ctx, group, req.Password, base)
	if err != nil {
		return res, augmentVolumeError(err, group)
	}

	temp := filepath.Join(base, tempDirName(jobID))
	if err := prepareTemp(temp); err != nil {
		return res, err
	}
	cleaned := false
	defer func() {
		if cleaned {
			return
		}
		if rmErr := os.RemoveAll(temp); rmErr != nil {
			slog.Warn("清理解压临时目录失败", "temp", temp, "err", rmErr)
		} else {
			// SPEC §14.2：失败或取消要记录被清理的临时目录路径，诊断日志可追溯。
			slog.Info("已清理解压临时目录", "temp", temp)
		}
	}()

	emitPhase(req.OnPhase, PhaseExtracting)
	err = s.Engine.Extract(ctx, engine.ExtractRequest{
		Archive:   group.First,
		Dest:      temp,
		Password:  req.Password,
		Encrypted: encrypted,
	}, req.OnProgress)
	if err != nil {
		return res, augmentVolumeError(err, group)
	}
	emitPhase(req.OnPhase, PhaseExtracted)

	// R5：先按磁盘上的原始字节修复名字，再判单根、再落位，保证最终目录名
	// 也是修复后的名字（SPEC §6.7）。改名失败只告警，不阻止后续流程。
	fix, fixErr := s.fixEncoding(temp, group, req.Encoding)
	res.Encoding = fix.Encoding
	res.EncodingFixed = fix.Applied
	if fixErr != nil || fix.Failed > 0 {
		res.Warnings = append(res.Warnings, Warning{
			Code:    WarningEncodingFixFailed,
			Message: "部分文件名编码修复失败，已保留原始字节",
		})
	}

	info, junkWarnings, err := inspectTemp(temp)
	if err != nil {
		return res, err
	}
	res.Warnings = append(res.Warnings, junkWarnings...)
	if len(info.Effective) == 0 {
		return res, apperr.New(apperr.CodeArchiveCorrupt, "包内没有可解压的内容", "确认文件不是空包或损坏")
	}
	files, err := countFiles(temp)
	if err != nil {
		return res, apperr.Wrap(err, "统计解压产物失败")
	}
	res.Files = files
	res.SingleRoot = info.SingleRoot

	emitPhase(req.OnPhase, PhaseLanding)
	target, landWarnings, err := land(base, temp, group.PackageName, info, !req.DisableSmart, req.OnTarget)
	if err != nil {
		return res, err
	}
	cleaned = true // land 已把临时目录 rename 走或清理掉
	res.Target = target
	res.Warnings = append(res.Warnings, landWarnings...)
	emitPhase(req.OnPhase, PhaseLanded)

	if !req.DeleteSource {
		return res, nil
	}
	if files == 0 {
		res.Warnings = append(res.Warnings, Warning{
			Code:    WarningSourceKeptNoFiles,
			Message: "包内只有目录，未删除源文件",
		})
		return res, nil
	}
	if !group.DeleteAllowed {
		res.Warnings = append(res.Warnings, Warning{
			Code:    WarningSourceDeleteDenied,
			Message: "本次不会删除源（无删除权限）",
		})
		return res, nil
	}
	emitPhase(req.OnPhase, PhaseDeleting)
	deleted, deleteWarnings, err := s.deleteSource(ctx, req.UID, group, req.OnDeleted)
	if err != nil {
		return res, err
	}
	res.Deleted = deleted
	res.Warnings = append(res.Warnings, deleteWarnings...)
	return res, nil
}

// groupFor 优先使用调用方传入的入队快照；没有时才重新 Analyze。
func (s *Service) groupFor(ctx context.Context, req Request) (Group, error) {
	if req.Group == nil {
		return s.Analyze(ctx, req.UID, req.Source)
	}
	g := *req.Group
	if g.First == "" || len(g.Members) == 0 {
		return Group{}, apperr.New(apperr.CodeInvalidRequest, "卷组快照不完整", "重新提交任务")
	}
	if s.Access == nil {
		return Group{}, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if !containsPath(g.Members, g.First) {
		g.Members = append([]string{g.First}, g.Members...)
	}
	if g.Total < len(g.Members) {
		g.Total = len(g.Members)
	}
	if _, err := s.Access.Check(ctx, req.UID, authz.OpRead, g.Members...); err != nil {
		return Group{}, err
	}
	if _, err := s.Access.Check(ctx, req.UID, authz.OpDelete, g.Members...); err == nil {
		g.DeleteAllowed = true
	} else {
		g.DeleteAllowed = false
	}
	if g.PackageName == "" {
		g.PackageName = safeName(paths.PackageStem(filepath.Base(g.First)))
	}
	return g, nil
}

// fixEncoding 在临时目录内做 R5 编码修复。
func (s *Service) fixEncoding(temp string, group Group, manual string) (codepage.FixReport, error) {
	return FixEncodingDir(temp, group.First, manual)
}

// FixEncodingDir 在给定临时目录上执行 R5；恢复落位时也会重跑一次，保证
// 引擎退出后崩溃的窗口内名字仍被修复（幂等：只动非法 UTF-8 的名字）。
func FixEncodingDir(temp, first, manual string) (codepage.FixReport, error) {
	return codepage.FixDir(temp, []byte(paths.PackageStem(first)), manual)
}

// precheck 按 SPEC §6.5 做空间预检，并返回是否应按加密包处理。
//
// 需要先解一层才能列大小的 tar.gz 家族直接跳过预检，交给 ENOSPC。
func (s *Service) precheck(ctx context.Context, group Group, password, base string) (bool, error) {
	// 有密码就按加密包处理，强制走 7zz；即使包其实未加密，也宁可放弃
	// bsdtar/unrar 回退，避免头部加密的包被误交 libarchive。
	encrypted := password != ""
	if !canPrecheck(group.First) {
		return encrypted, nil
	}
	listed, err := s.Engine.List(ctx, engine.ListRequest{Archive: group.First, Password: password})
	if err != nil {
		return false, err
	}
	var total int64
	for _, entry := range listed.Entries {
		if entry.Encrypted {
			encrypted = true
		}
		if entry.Size > 0 {
			total = satAdd(total, entry.Size)
		}
	}
	free, err := s.freeBytes(base)
	if err != nil {
		// 平台不支持查询时不能假装空间充足；跳过预检，靠 ENOSPC 归因。
		return encrypted, nil
	}
	if free < uint64(requiredSpace(total)) {
		return encrypted, apperr.New(apperr.CodeDiskFull, "磁盘空间不足", "清理空间后重试")
	}
	return encrypted, nil
}

func (s *Service) freeBytes(path string) (uint64, error) {
	if s.FreeBytes != nil {
		return s.FreeBytes(path)
	}
	return disk.FreeBytes(path)
}

// ResolveBase 校验并解析目标目录，供任务层入队时预检。
func (s *Service) ResolveBase(ctx context.Context, uid int, dest, first string) (string, error) {
	return s.resolveBase(ctx, uid, dest, Group{First: first})
}

func (s *Service) resolveBase(ctx context.Context, uid int, dest string, group Group) (string, error) {
	base := strings.TrimSpace(dest)
	if base == "" {
		base = filepath.Dir(group.First)
	}
	if s.Access == nil {
		return "", apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	real, err := s.Access.Check(ctx, uid, authz.OpWrite, base)
	if err != nil {
		return "", err
	}
	if len(real) != 1 {
		return "", apperr.New(apperr.CodeInternal, "目标目录解析异常", "反馈诊断信息")
	}
	st, err := os.Stat(real[0])
	if err != nil || !st.IsDir() {
		return "", destNotWritable("目标目录不可写", "目标路径不是目录")
	}
	return real[0], nil
}

func normalizeJobID(id string) (string, error) {
	id = strings.TrimSpace(id)
	if id == "" {
		b := make([]byte, 8)
		if _, err := rand.Read(b); err != nil {
			return "", apperr.Wrap(err, "生成任务 ID 失败")
		}
		return hex.EncodeToString(b), nil
	}
	if len(id) > 64 {
		return "", invalidJobID()
	}
	for i := 0; i < len(id); i++ {
		c := id[i]
		if (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9') || c == '_' || c == '-' {
			continue
		}
		return "", invalidJobID()
	}
	return id, nil
}

func invalidJobID() *apperr.Error {
	return apperr.New(apperr.CodeInvalidRequest, "任务 ID 不合法", "重新提交任务")
}

func tempDirName(jobID string) string { return ".easyzip-tmp-" + jobID }

func prepareTemp(path string) error {
	fi, err := os.Lstat(path)
	switch {
	case err == nil:
		if fi.Mode()&os.ModeSymlink != 0 {
			return destNotWritable("临时目录被符号链接占用", path)
		}
		if !fi.IsDir() {
			return destNotWritable("临时目录被同名文件占用", path)
		}
		// 只清理本次 job 自己的临时目录；路径由 base + jobID 唯一确定。
		if err := os.RemoveAll(path); err != nil {
			return destNotWritable("无法清理上次的临时目录", err.Error())
		}
	case os.IsNotExist(err):
	default:
		return apperr.Wrap(err, "检查临时目录失败")
	}
	if err := os.Mkdir(path, 0o700); err != nil {
		return destNotWritable("无法创建临时目录", err.Error())
	}
	return nil
}

func augmentVolumeError(err error, group Group) error {
	var ae *apperr.Error
	if !errors.As(err, &ae) || len(group.Missing) == 0 {
		return err
	}
	names := make([]string, 0, len(group.Missing))
	for _, missing := range group.Missing {
		names = append(names, filepath.Base(missing))
	}
	total := group.Total
	if total <= 0 {
		total = len(group.Members) + len(group.Missing)
	}
	joined := strings.Join(names, "、")
	cp := *ae
	if ae.Code == apperr.CodeMissingVolume {
		cp.Message = fmt.Sprintf("本地缺少卷 %s（期望 %d 卷）", joined, total)
		cp.Hint = "补齐该卷后重试"
		return &cp
	}
	// 引擎把缺卷报成损坏或普通失败时，不改错误码，在用户可见文案里
	// 点名入队快照的缺口；措辞只陈述本地事实，不宣称缺卷就是失败原因。
	gap := fmt.Sprintf("本地编号缺 %s（期望 %d 卷）", joined, total)
	cp.Message = strings.TrimRight(ae.Message, "。.!！?？") + "；" + gap
	return &cp
}

func emitPhase(fn func(Phase), phase Phase) {
	if fn != nil {
		fn(phase)
	}
}

func canPrecheck(first string) bool {
	lower := strings.ToLower(first)
	for _, suffix := range []string{
		".tar.gz", ".tgz", ".tar.bz2", ".tbz2", ".tbz",
		".tar.xz", ".txz", ".tar.zst", ".tzst", ".tar.lz4",
	} {
		if strings.HasSuffix(lower, suffix) {
			return false
		}
	}
	return true
}

const precheckMargin = int64(256 << 20)

func requiredSpace(total int64) int64 {
	if total <= 0 {
		return precheckMargin
	}
	margin := total / 20
	if margin < precheckMargin {
		margin = precheckMargin
	}
	if total > math.MaxInt64-margin {
		return math.MaxInt64
	}
	return total + margin
}

func satAdd(a, b int64) int64 {
	if b > 0 && a > math.MaxInt64-b {
		return math.MaxInt64
	}
	return a + b
}

func destNotWritable(message, detail string) *apperr.Error {
	ae := apperr.New(apperr.CodeDestNotWritable, message, "检查目标目录权限或磁盘状态")
	if detail != "" {
		ae.Detail = detail
	}
	return ae
}
