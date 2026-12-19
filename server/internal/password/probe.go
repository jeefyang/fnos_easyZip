// Package password 实现试库：按候选顺序验证密码，命中才返回。
//
// 候选顺序（SPEC §6.4）：显式密码 → 本包绑定条目 → 最近命中（最多 20 条）
// → 库内顺序。验证分两级：先用列表模式做头部探针，再只测一个最小非空条目。
// 同一时刻全局只允许一个试库（SPEC §14.3）。调用方只应在加密包上使用本包；
// 非加密包会由加密门禁直接返回，不进入试库。
package password

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/engine"
	"easyzip/internal/fingerprint"
	"easyzip/internal/store"
	"easyzip/internal/vault"
)

// 候选来源。
const (
	SourceExplicit = "explicit"
	SourceBound    = "bound"
	SourceRecent   = "recent"
	SourceVault    = "vault"
)

// Prober 是试库需要的最小引擎接口，*engine.Manager 直接满足。
type Prober interface {
	List(ctx context.Context, req engine.ListRequest) (engine.ListResult, error)
	Test(ctx context.Context, req engine.TestRequest) error
}

// Candidate 是一个待验证的密码候选。
type Candidate struct {
	ID       string `json:"id,omitempty"`
	Name     string `json:"name,omitempty"`
	Password string `json:"password"`
	Source   string `json:"source"`
}

// Result 是一次试库的结果。AllFailed 为真时调用方应转 waiting_password；
// NotEncrypted 为真表示包没有加密，不应进入试库。
type Result struct {
	Hit          *Candidate `json:"hit,omitempty"`
	Tried        int        `json:"tried"`
	AllFailed    bool       `json:"allFailed"`
	NotEncrypted bool       `json:"notEncrypted,omitempty"`
}

// ProgressFunc 在每个候选开始前调用，tried 从 1 开始。
type ProgressFunc func(tried, total int, c Candidate)

// Request 是一次试库请求。Categories 非空时只使用带这些分类标签的库内
// 条目；未分类条目按 default 分类处理。
type Request struct {
	UID        string
	Archive    string
	Explicit   string
	Auto       bool
	Categories []string
	Progress   ProgressFunc
}

// Service 串行化全局试库。
type Service struct {
	store  *store.Store
	vault  *vault.Service
	prober Prober
	mu     sync.Mutex
}

// New 创建试库服务。
func New(st *store.Store, v *vault.Service, prober Prober) *Service {
	return &Service{store: st, vault: v, prober: prober}
}

// Try 按候选顺序试库。密码错误继续下一个；损坏、缺卷等非密码错误立即返回。
func (s *Service) Try(ctx context.Context, req Request) (Result, error) {
	if req.UID == "" || req.Archive == "" {
		return Result{}, apperr.New(apperr.CodeInvalidRequest, "试库参数不完整", "请重新提交任务")
	}

	// 全局串行：同一时刻只允许一个任务处于试库阶段。
	s.mu.Lock()
	defer s.mu.Unlock()

	encrypted, err := s.isEncrypted(ctx, req.Archive)
	if err != nil {
		return Result{}, err
	}
	if !encrypted {
		return Result{NotEncrypted: true}, nil
	}

	fp, err := fingerprint.ContentFingerprint(req.Archive)
	if err != nil {
		return Result{}, apperr.Wrap(err, "计算内容指纹失败")
	}
	candidates, err := s.candidates(req, fp)
	if err != nil {
		return Result{}, err
	}

	res := Result{}
	for _, c := range candidates {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		res.Tried++
		if req.Progress != nil {
			req.Progress(res.Tried, len(candidates), c)
		}
		if err := s.verify(ctx, req.Archive, c.Password); err != nil {
			if isWrongPassword(err) {
				continue
			}
			return res, err
		}
		now := time.Now().UTC()
		entryID := c.ID
		if entryID == "" {
			// 显式密码若与库内条目相同，也要记一次使用并补上绑定。
			if entries, err := s.vault.List(req.UID); err != nil {
				slog.Warn("try-vault match explicit", "uid", req.UID, "err", err)
			} else {
				for _, e := range entries {
					if e.Password == c.Password {
						entryID = e.ID
						break
					}
				}
			}
		}
		if entryID != "" {
			if err := s.vault.Touch(req.UID, entryID, now); err != nil {
				slog.Warn("try-vault touch", "uid", req.UID, "entry", entryID, "err", err)
			}
			if err := s.store.BindPassword(req.UID, fp, entryID, now); err != nil {
				slog.Warn("try-vault bind", "uid", req.UID, "entry", entryID, "err", err)
			}
			if c.ID == "" {
				c.ID = entryID
			}
		}
		hit := c
		res.Hit = &hit
		return res, nil
	}
	res.AllFailed = true
	return res, nil
}

// isEncrypted 用无密码列表判断包是否需要密码。头部加密会让列表直接报
// PASSWORD_REQUIRED；AES zip 等可读文件头的情况则看条目的 Encrypted 标记。
func (s *Service) isEncrypted(ctx context.Context, archive string) (bool, error) {
	res, err := s.prober.List(ctx, engine.ListRequest{Archive: archive})
	if err != nil {
		var ae *apperr.Error
		if errors.As(err, &ae) &&
			(ae.Code == apperr.CodePasswordRequired || ae.Code == apperr.CodePasswordWrong) {
			return true, nil
		}
		return false, err
	}
	for _, e := range res.Entries {
		if e.Encrypted {
			return true, nil
		}
	}
	// RAR 的加密标记依赖 7zz；生产包固定随附 7zz（SPEC §14.3）。
	// 只配置 unrar 时列表不暴露加密标记，无法安全判定，按未加密继续。
	return false, nil
}

func (s *Service) candidates(req Request, fp string) ([]Candidate, error) {
	out := make([]Candidate, 0, 24)
	seen := make(map[string]bool)
	add := func(c Candidate) {
		if c.Password == "" {
			return
		}
		// 同一个库内条目可能同时出现在绑定与最近命中里，按 id 去重；
		// 不同条目即使密码相同也各自计数，保持「已试 N 个」按条目计算。
		if c.ID != "" {
			if seen[c.ID] {
				return
			}
			seen[c.ID] = true
		}
		out = append(out, c)
	}

	if req.Explicit != "" {
		add(Candidate{Password: req.Explicit, Source: SourceExplicit, Name: "统一密码"})
	}
	if !req.Auto {
		return out, nil
	}

	entries, err := s.vault.List(req.UID)
	if err != nil {
		return nil, err
	}
	inCategory := func(e vault.Entry) bool {
		if len(req.Categories) == 0 {
			return true
		}
		tags := e.Tags
		if len(tags) == 0 {
			tags = []string{"default"}
		}
		for _, tag := range tags {
			for _, want := range req.Categories {
				if tag == want {
					return true
				}
			}
		}
		return false
	}
	byID := make(map[string]vault.Entry, len(entries))
	for _, e := range entries {
		if inCategory(e) {
			byID[e.ID] = e
		}
	}

	meta, err := s.store.LoadArchiveMeta(req.UID)
	if err != nil {
		return nil, err
	}
	if binding, ok := meta.LookupPassword(fp); ok {
		if e, ok := byID[binding.EntryID]; ok {
			add(Candidate{ID: e.ID, Name: e.Name, Password: e.Password, Source: SourceBound})
		}
	}

	recent, err := s.vault.Recent(req.UID, 20)
	if err != nil {
		return nil, err
	}
	for _, e := range recent {
		if !inCategory(e) {
			continue
		}
		add(Candidate{ID: e.ID, Name: e.Name, Password: e.Password, Source: SourceRecent})
	}
	for _, e := range entries {
		if !inCategory(e) {
			continue
		}
		add(Candidate{ID: e.ID, Name: e.Name, Password: e.Password, Source: SourceVault})
	}
	return out, nil
}

func (s *Service) verify(ctx context.Context, archive, password string) error {
	res, err := s.prober.List(ctx, engine.ListRequest{Archive: archive, Password: password})
	if err != nil {
		return err
	}
	// 没有文件条目时仍做一次整套测试，保证「命中才整套解压」的两级验证。
	req := engine.TestRequest{Archive: archive, Password: password}
	if name := probeEntryName(res.Entries); name != "" {
		req.Entries = []string{name}
	}
	return s.prober.Test(ctx, req)
}

// probeEntryName 选最小的非空文件条目做单条目测试；没有文件时退回第一个文件。
func probeEntryName(entries []engine.Entry) string {
	best := ""
	var bestSize int64
	for _, e := range entries {
		if e.IsDir || e.Size <= 0 || e.Name == "" {
			continue
		}
		if best == "" || e.Size < bestSize {
			best, bestSize = e.Name, e.Size
		}
	}
	if best != "" {
		return best
	}
	for _, e := range entries {
		if !e.IsDir && e.Name != "" {
			return e.Name
		}
	}
	return ""
}

func isWrongPassword(err error) bool {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return ae.Code == apperr.CodePasswordWrong || ae.Code == apperr.CodePasswordRequired
	}
	return false
}
