package job

import (
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/codepage"
	"easyzip/internal/compress"
	"easyzip/internal/extract"
	"easyzip/internal/fingerprint"
	"easyzip/internal/password"
	"easyzip/internal/paths"
	"easyzip/internal/store"
)

// PathChecker 是任务层需要的授权判定接口，便于测试替换。
type PathChecker interface {
	Check(ctx context.Context, uid int, op authz.Operation, rawPaths ...string) ([]string, error)
	CheckPaths(ctx context.Context, uid int, op authz.Operation, rawPaths ...string) ([]authz.PathResult, error)
	CheckAccess(ctx context.Context, uid int, readPaths, writePaths []string) ([]authz.PathResult, []authz.PathResult, error)
}

// Extractor 是任务层需要的最小解压服务接口，便于测试替换。
type Extractor interface {
	Analyze(ctx context.Context, uid int, source string) (extract.Group, error)
	ResolveGroup(source string) (extract.Group, error)
	SnapshotGroup(g *extract.Group) error
	ResolveBase(ctx context.Context, uid int, dest, first string) (string, error)
	Extract(ctx context.Context, req extract.Request) (extract.Result, error)
	DeleteSource(ctx context.Context, uid int, group extract.Group) ([]string, []extract.Warning, error)
}

// PasswordTrier 是试库需要的最小接口，*password.Service 直接满足。
type PasswordTrier interface {
	Try(ctx context.Context, req password.Request) (password.Result, error)
}

// PasswordUsage 记录成功使用过的密码，*vault.Service 直接满足。
type PasswordUsage interface {
	TouchPassword(uid, password string, at time.Time) error
}

// Compressor 是压缩任务需要的最小接口，*compress.Service 直接满足。
type Compressor interface {
	Compress(ctx context.Context, req compress.Request) (compress.Result, error)
}

// Options 是「全部 N 个」或单包覆盖的入队选项。指针字段用于区分「继承」
// 与「显式设为零值」。
type Options struct {
	DestMode        *string   `json:"destMode,omitempty"`
	Dest            *string   `json:"dest,omitempty"`
	SmartExtract    *bool     `json:"smartExtract,omitempty"`
	Overwrite       *string   `json:"overwrite,omitempty"`
	Encoding        *string   `json:"encoding,omitempty"`
	DeleteSource    *bool     `json:"deleteSource,omitempty"`
	TryVault        *bool     `json:"tryVault,omitempty"`
	VaultCategories *[]string `json:"vaultCategories,omitempty"`
	Password        *string   `json:"password,omitempty"`
}

// Defaults 与 Options 同形，表示整批默认值。
type Defaults = Options

// Item 是一个卷组入口。
type Item struct {
	Path    string   `json:"path"`
	Options *Options `json:"options,omitempty"`
}

// SubmitRequest 是 POST /api/jobs 的解压分支。
type SubmitRequest struct {
	Kind     string   `json:"kind"`
	Items    []Item   `json:"items"`
	Defaults Defaults `json:"defaults"`

	// 压缩分支字段，见 SPEC §9.2.2。
	Sources      []string `json:"sources"`
	Dest         string   `json:"dest"`
	Format       string   `json:"format"`
	Level        int      `json:"level"`
	Password     *string  `json:"password"`
	SplitSize    int64    `json:"splitSize"`
	Method       string   `json:"method"`
	Solid        *bool    `json:"solid"`
	Dictionary   *string  `json:"dictionary"`
	TestAfter    bool     `json:"testAfter"`
	DeleteSource bool     `json:"deleteSource"`
}

// ListOptions 是任务列表查询。
type ListOptions struct {
	States   []State
	Cursor   string
	Limit    int
	ScopeAll bool
}

// Manager 持有任务表、队列与并发池。可被 HTTP 处理并发调用。
type Manager struct {
	mu          sync.Mutex
	st          *store.Store
	access      PathChecker
	svc         Extractor
	comp        Compressor
	pw          PasswordTrier
	usage       PasswordUsage
	concurrency int

	jobs     map[string]*Job
	userJobs map[int][]string
	loaded   map[int]bool
	running  map[string]context.CancelFunc
	probing  map[string]context.CancelFunc
	retrying map[string]bool
	deleting map[string]bool
	stalled  map[string]bool

	ctx      context.Context
	stop     context.CancelFunc
	wg       sync.WaitGroup
	wake     chan struct{}
	rr       int
	stopping bool
	started  bool

	now   func() time.Time
	idgen func(time.Time) string

	retryDelay   time.Duration
	stallTimeout time.Duration
	tempSample   time.Duration
	maxHistory   int
}

// NewManager 创建任务管理器。concurrency 为 0 时默认 2，超出 1–4 时收敛。
func NewManager(st *store.Store, access PathChecker, svc Extractor, concurrency int) *Manager {
	if concurrency <= 0 {
		concurrency = 2
	}
	if concurrency > 4 {
		concurrency = 4
	}
	return &Manager{
		st:           st,
		access:       access,
		svc:          svc,
		concurrency:  concurrency,
		jobs:         make(map[string]*Job),
		userJobs:     make(map[int][]string),
		loaded:       make(map[int]bool),
		running:      make(map[string]context.CancelFunc),
		probing:      make(map[string]context.CancelFunc),
		retrying:     make(map[string]bool),
		deleting:     make(map[string]bool),
		stalled:      make(map[string]bool),
		wake:         make(chan struct{}, 1),
		now:          time.Now,
		idgen:        NewID,
		retryDelay:   2 * time.Second,
		stallTimeout: 30 * time.Minute,
		tempSample:   30 * time.Second,
		maxHistory:   maxTerminalHistory,
	}
}

// Start 启动调度循环。重复调用无副作用。
// 启动时先合并 users/*/jobs.json，按 SPEC §8.2 的 phase 矩阵收敛中断任务，
// 再开始调度；恢复失败的分片只记日志，不阻止服务启动。
func (m *Manager) Start(ctx context.Context) {
	m.mu.Lock()
	if m.started {
		m.mu.Unlock()
		return
	}
	m.started = true
	m.ctx, m.stop = context.WithCancel(ctx)
	if err := m.recoverLocked(); err != nil {
		slog.Warn("任务恢复未完全成功", "err", err)
	}
	m.wg.Add(1)
	m.mu.Unlock()
	go m.loop()
}

// Stop 停止调度并取消运行中的解压。任务状态保留在磁盘上，由 T9 的恢复流程收敛。
func (m *Manager) Stop() {
	m.mu.Lock()
	m.stopping = true
	if m.stop != nil {
		m.stop()
	}
	m.mu.Unlock()
	m.wg.Wait()
}

// SetPasswordTrier 注入试库服务；应在 Start 前调用。
func (m *Manager) SetPasswordTrier(pw PasswordTrier) {
	m.mu.Lock()
	m.pw = pw
	m.mu.Unlock()
}

// SetPasswordUsage 注入密码使用记录器；应在 Start 前调用。
func (m *Manager) SetPasswordUsage(usage PasswordUsage) {
	m.mu.Lock()
	m.usage = usage
	m.mu.Unlock()
}

// recordPasswordUse 在任务成功使用密码后更新密码库的最近使用时间与次数。
func (m *Manager) recordPasswordUse(uid int, password string) {
	if password == "" {
		return
	}
	m.mu.Lock()
	usage := m.usage
	now := m.now().UTC()
	m.mu.Unlock()
	if usage == nil {
		return
	}
	if err := usage.TouchPassword(strconv.Itoa(uid), password, now); err != nil {
		slog.Warn("记录密码使用失败", "uid", uid, "err", err)
	}
}

// SetCompressor 注入压缩服务；未配置时压缩入队返回 503。
func (m *Manager) SetCompressor(c Compressor) {
	m.mu.Lock()
	m.comp = c
	m.mu.Unlock()
}

// Concurrency 返回当前全局并发数。
func (m *Manager) Concurrency() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.concurrency
}

// SetConcurrency 修改全局并发数（1–4）。
func (m *Manager) SetConcurrency(n int) error {
	if n < 1 || n > 4 {
		return apperr.New(apperr.CodeInvalidRequest, "并发数必须在 1 到 4 之间", "选择 1–4 之间的值")
	}
	m.mu.Lock()
	m.concurrency = n
	m.wakeLocked()
	m.mu.Unlock()
	return nil
}

// maxJobPasswordBytes 与密码库条目上限一致（SPEC §9.2）。
const maxJobPasswordBytes = 1024

// SetPassword 批量补密码：把密码应用到本人的 queued/waiting_password 任务。
// waiting_password 回到原 order 重新排队；运行中的任务无法改密码，直接跳过。
// 密码不落盘，进程重启后仍需重新提供（SPEC §8.1、§8.3）。
func (m *Manager) SetPassword(uid int, ids []string, password string) ([]*Job, error) {
	if uid <= 0 {
		return nil, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if len(ids) == 0 {
		return nil, apperr.New(apperr.CodeInvalidRequest, "至少提供一个任务 id", "刷新任务列表后重试")
	}
	if password == "" {
		return nil, apperr.New(apperr.CodeInvalidRequest, "密码不能为空", "输入密码后重试")
	}
	if len(password) > maxJobPasswordBytes {
		return nil, apperr.New(apperr.CodeInvalidRequest, "密码过长", "密码不能超过 1024 字节")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(ids))
	var targets []*Job
	for _, id := range ids {
		if seen[id] {
			continue
		}
		seen[id] = true
		j := m.jobs[id]
		if j == nil || j.OwnerUID != uid {
			return nil, jobNotFound()
		}
		targets = append(targets, j)
	}
	out := []*Job{}
	changed := false
	for _, j := range targets {
		if j.State != StateQueued && j.State != StateWaitingPassword {
			continue
		}
		// 正在试库的任务不从补密码接口改状态；等试库结果落定后再处理，
		// 本轮返回的 jobs 只含实际应用了密码的任务。
		if _, busy := m.probing[j.ID]; busy {
			continue
		}
		j.Password = password
		j.Prepared = false
		j.PasswordTouched = false
		j.ValidatePassword = true
		j.PasswordConflict = false
		j.Error = nil
		j.Phase = nil
		j.Progress = nil
		j.CurrentFile = nil
		j.RetryAt = time.Time{}
		if j.State == StateWaitingPassword {
			removeJobTemp(j)
			j.State = StateQueued
			j.EndedAt = nil
		}
		changed = true
		out = append(out, cloneJob(j))
	}
	if changed {
		if err := m.persistLocked(uid); err != nil {
			return nil, err
		}
		m.wakeLocked()
	}
	return out, nil
}

// Submit 执行 R0 归组、去重与入队。单包失败进 rejected[]，不影响其余项。
func (m *Manager) Submit(ctx context.Context, uid int, req SubmitRequest) (SubmitResult, error) {
	out := SubmitResult{Jobs: []*Job{}, Rejected: []Rejected{}}
	if uid <= 0 {
		return out, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	kind := Kind(strings.ToLower(strings.TrimSpace(req.Kind)))
	switch kind {
	case "", KindExtract:
		kind = KindExtract
	case "compress":
		return m.submitCompress(ctx, uid, req)
	default:
		return out, apperr.New(apperr.CodeInvalidRequest, "不支持的任务类型", "kind 只能是 extract 或 compress")
	}
	if m.svc == nil {
		return out, apperr.New(apperr.CodeInternal, "任务服务未配置", "反馈诊断信息")
	}
	if len(req.Items) == 0 {
		return out, apperr.New(apperr.CodeInvalidRequest, "至少提交一个文件", "选择一个或多个压缩包")
	}

	type candidate struct {
		path  string
		group extract.Group
		base  string
		opts  resolvedOptions
	}
	type pending struct {
		path string
		opts resolvedOptions
	}
	var items []pending
	for _, item := range req.Items {
		path := item.Path
		if strings.TrimSpace(path) == "" {
			out.Rejected = append(out.Rejected, Rejected{Path: item.Path, Code: string(apperr.CodeInvalidRequest), Message: "路径不能为空"})
			continue
		}
		if !paths.IsArchiveName(filepath.Base(path)) {
			out.Rejected = append(out.Rejected, Rejected{
				Path:    path,
				Code:    string(apperr.CodeUnsupportedFormat),
				Message: "不是受支持的压缩包",
			})
			continue
		}
		opts, err := resolveOptions(req.Defaults, item.Options)
		if err != nil {
			code, msg := errorParts(err)
			out.Rejected = append(out.Rejected, Rejected{Path: path, Code: code, Message: msg})
			continue
		}
		items = append(items, pending{path: path, opts: opts})
	}
	if len(items) == 0 {
		return out, nil
	}
	if m.access == nil {
		return out, apperr.New(apperr.CodeInternal, "授权服务未配置", "反馈诊断信息")
	}

	// 入口路径一次批量授权；逐项结果用于 rejected[]，不逐项调用平台。
	entryPaths := make([]string, len(items))
	for i := range items {
		entryPaths[i] = items[i].path
	}
	entryResults, err := m.access.CheckPaths(ctx, uid, authz.OpRead, entryPaths...)
	if err != nil {
		return out, err
	}
	var candidates []candidate
	for i, it := range items {
		if entryResults[i].Err != nil {
			code, msg := errorParts(entryResults[i].Err)
			out.Rejected = append(out.Rejected, Rejected{Path: it.path, Code: code, Message: msg})
			continue
		}
		group, err := m.svc.ResolveGroup(entryResults[i].Path)
		if err != nil {
			code, msg := errorParts(err)
			out.Rejected = append(out.Rejected, Rejected{Path: it.path, Code: code, Message: msg})
			continue
		}
		base := it.opts.dest
		if it.opts.destMode != "custom" {
			base = filepath.Dir(group.First)
		}
		candidates = append(candidates, candidate{path: it.path, group: group, base: base, opts: it.opts})
	}
	if len(candidates) == 0 {
		return out, nil
	}

	// 成员读权限与目标写权限合并为一次批量授权，仍保留逐包结果。
	members := make([]string, 0)
	memberOwner := make([]int, 0)
	for ci, c := range candidates {
		for _, member := range c.group.Members {
			members = append(members, member)
			memberOwner = append(memberOwner, ci)
		}
	}
	bases := make([]string, len(candidates))
	for i := range candidates {
		bases[i] = candidates[i].base
	}
	memberResults, baseResults, err := m.access.CheckAccess(ctx, uid, members, bases)
	if err != nil {
		return out, err
	}
	bad := make(map[int]error)
	for i, res := range memberResults {
		if res.Err != nil {
			bad[memberOwner[i]] = res.Err
		}
	}
	for i, res := range baseResults {
		if res.Err != nil {
			bad[i] = res.Err
			continue
		}
		candidates[i].base = res.Path
	}
	good := make([]candidate, 0, len(candidates))
	for ci, c := range candidates {
		if err, ok := bad[ci]; ok {
			code, msg := errorParts(err)
			out.Rejected = append(out.Rejected, Rejected{Path: c.path, Code: code, Message: msg})
			continue
		}
		st, err := os.Stat(c.base)
		if err != nil || !st.IsDir() {
			out.Rejected = append(out.Rejected, Rejected{
				Path:    c.path,
				Code:    string(apperr.CodeDestNotWritable),
				Message: "目标目录不可写",
			})
			continue
		}
		// 成员 ACL 通过后再读 dev/ino/size/mtime，避免授权前读成员元数据。
		if err := m.svc.SnapshotGroup(&candidates[ci].group); err != nil {
			code, msg := errorParts(err)
			out.Rejected = append(out.Rejected, Rejected{Path: c.path, Code: code, Message: msg})
			continue
		}
		c = candidates[ci]
		good = append(good, c)
	}
	candidates = good
	if len(candidates) == 0 {
		return out, nil
	}

	// 按包记忆的编码（SPEC §6.7）：未显式选择时按内容指纹找回上次的手动
	// 选择；显式选择则写回，供下次入队与列表预览复用。
	uidKey := strconv.Itoa(uid)
	for i := range candidates {
		fp, err := fingerprint.ContentFingerprint(candidates[i].group.First)
		if err != nil {
			slog.Warn("计算内容指纹失败，跳过编码记忆", "path", candidates[i].path, "err", err)
			continue
		}
		if candidates[i].opts.encoding == "auto" {
			if m.st == nil {
				continue
			}
			enc, ok, err := m.st.Encoding(uidKey, fp)
			if err != nil {
				slog.Warn("读取编码记忆失败", "path", candidates[i].path, "err", err)
				continue
			}
			if ok && codepage.Supported(enc) {
				if canon, cerr := codepage.Canonical(enc); cerr && canon != "auto" {
					candidates[i].opts.encoding = canon
				}
			}
			continue
		}
		if m.st == nil {
			continue
		}
		if err := m.st.SetEncoding(uidKey, fp, candidates[i].opts.encoding); err != nil {
			slog.Warn("写入编码记忆失败", "path", candidates[i].path, "err", err)
		}
	}

	// 删源权限提前提示（SPEC §6.9）：入队时就能查 deletable，缺权限只提示不阻止。
	deleteDenied := make(map[int]bool)
	for i := range candidates {
		if !candidates[i].opts.deleteSource {
			continue
		}
		if _, err := m.access.Check(ctx, uid, authz.OpDelete, candidates[i].group.Members...); err != nil {
			deleteDenied[i] = true
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return out, err
	}
	now := m.now().UTC()
	var added []string
	for ci := range candidates {
		c := candidates[ci]
		if m.findActiveLocked(uid, c.group.First) != "" {
			out.Rejected = append(out.Rejected, Rejected{Path: c.path, Code: string(apperr.CodeDuplicateJob), Message: "已在队列"})
			continue
		}
		order := m.nextOrderLocked(uid)
		warnings := []Warning{}
		if deleteDenied[ci] {
			warnings = append(warnings, Warning{
				Code:    extract.WarningSourceDeleteDenied,
				Message: "无删除权限，本次不会删除源",
			})
		}
		j := &Job{
			ID:              m.idgen(now),
			OwnerUID:        uid,
			Kind:            kind,
			State:           StateQueued,
			Name:            c.group.PackageName,
			Source:          append([]string(nil), c.group.Members...),
			Order:           order,
			Warnings:        warnings,
			Volumes:         volumesOf(c.group),
			CreatedAt:       now,
			Group:           &c.group,
			BaseDir:         c.base,
			DestMode:        c.opts.destMode,
			DestDir:         c.opts.dest,
			Encoding:        c.opts.encoding,
			SmartExtract:    c.opts.smart,
			DeleteSource:    c.opts.deleteSource,
			TryVault:        c.opts.tryVault,
			VaultCategories: append([]string(nil), c.opts.vaultCategories...),
			Password:        c.opts.password,
		}
		m.jobs[j.ID] = j
		m.userJobs[uid] = append(m.userJobs[uid], j.ID)
		added = append(added, j.ID)
		out.Jobs = append(out.Jobs, cloneJob(j))
	}
	if len(added) > 0 {
		if err := m.persistLocked(uid); err != nil {
			for _, id := range added {
				delete(m.jobs, id)
			}
			m.userJobs[uid] = removeIDs(m.userJobs[uid], added)
			return SubmitResult{Jobs: []*Job{}, Rejected: out.Rejected}, err
		}
		m.wakeLocked()
	}
	return out, nil
}

type resolvedOptions struct {
	destMode        string
	dest            string
	overwrite       string
	encoding        string
	smart           bool
	deleteSource    bool
	tryVault        bool
	vaultCategories []string
	password        string
}

func resolveOptions(def Defaults, item *Options) (resolvedOptions, error) {
	r := resolvedOptions{destMode: "here", overwrite: "rename", encoding: "auto", smart: true, tryVault: true}
	apply := func(o Options) {
		if o.DestMode != nil {
			r.destMode = strings.TrimSpace(*o.DestMode)
		}
		if o.Dest != nil {
			r.dest = strings.TrimSpace(*o.Dest)
		}
		if o.Overwrite != nil {
			r.overwrite = strings.TrimSpace(*o.Overwrite)
		}
		if o.Encoding != nil {
			r.encoding = strings.TrimSpace(*o.Encoding)
		}
		if o.SmartExtract != nil {
			r.smart = *o.SmartExtract
		}
		if o.DeleteSource != nil {
			r.deleteSource = *o.DeleteSource
		}
		if o.TryVault != nil {
			r.tryVault = *o.TryVault
		}
		if o.VaultCategories != nil {
			r.vaultCategories = r.vaultCategories[:0]
			for _, raw := range *o.VaultCategories {
				if tag := strings.TrimSpace(raw); tag != "" {
					r.vaultCategories = append(r.vaultCategories, tag)
				}
			}
		}
		if o.Password != nil {
			r.password = *o.Password
		}
	}
	apply(Options(def))
	if item != nil {
		apply(*item)
	}
	if r.destMode == "" {
		r.destMode = "here"
	}
	if r.overwrite == "" {
		r.overwrite = "rename"
	}
	if r.encoding == "" {
		r.encoding = "auto"
	}
	switch r.destMode {
	case "here":
	case "custom":
		if r.dest == "" || !filepath.IsAbs(r.dest) {
			return r, apperr.New(apperr.CodeInvalidRequest, "自定义目标目录必须是绝对路径", "选择一个已授权目录")
		}
	default:
		return r, apperr.New(apperr.CodeInvalidRequest, "目标目录模式不合法", "destMode 只能是 here 或 custom")
	}
	if r.overwrite != "rename" {
		return r, apperr.New(apperr.CodeInvalidRequest, "覆盖策略只能是 rename", "目标已存在时自动加序号")
	}
	if !codepage.Supported(r.encoding) {
		return r, apperr.New(apperr.CodeInvalidRequest, "文件名编码取值不合法", "选择自动或受支持的编码")
	}
	if canon, ok := codepage.Canonical(r.encoding); ok {
		if canon == "auto" {
			r.encoding = "auto"
		} else {
			r.encoding = canon
		}
	}
	return r, nil
}

func errorParts(err error) (string, string) {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return string(ae.Code), ae.Message
	}
	return "INTERNAL", err.Error()
}

// List 返回当前用户或管理员全量的任务列表。
func (m *Manager) List(_ context.Context, uid int, isAdmin bool, opts ListOptions) (ListResult, error) {
	out := ListResult{Jobs: []*Job{}}
	if opts.ScopeAll && !isAdmin {
		return out, apperr.New(apperr.CodeACLDenied, "只有管理员可以查看全部任务", "取消 scope=all")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return out, err
	}
	uids := []int{uid}
	if opts.ScopeAll {
		uids = m.allUserIDsLocked()
		for _, u := range uids {
			if err := m.ensureLoadedLocked(u); err != nil {
				return out, err
			}
		}
	}
	states := make(map[State]bool, len(opts.States))
	for _, s := range opts.States {
		states[s] = true
	}
	var jobs []*Job
	for _, u := range uids {
		for _, id := range m.userJobs[u] {
			j := m.jobs[id]
			if j == nil {
				continue
			}
			if len(states) > 0 && !states[j.State] {
				continue
			}
			jobs = append(jobs, j)
		}
	}
	sortJobs(jobs)
	start := 0
	if opts.Cursor != "" {
		id, err := decodeCursor(opts.Cursor)
		if err != nil {
			return out, apperr.New(apperr.CodeInvalidRequest, "分页游标不合法", "重新加载任务列表")
		}
		for i, j := range jobs {
			if j.ID == id {
				start = i + 1
				break
			}
		}
	}
	limit := opts.Limit
	if limit <= 0 {
		limit = 50
	}
	if limit > 200 {
		limit = 200
	}
	end := start + limit
	if end > len(jobs) {
		end = len(jobs)
	}
	for _, j := range jobs[start:end] {
		cp := cloneJob(j)
		cp.Deleted = nil
		out.Jobs = append(out.Jobs, cp)
	}
	if end < len(jobs) && end > start {
		out.NextCursor = encodeCursor(jobs[end-1])
	}
	return out, nil
}

// Get 返回任务详情；非 owner 非管理员按不存在处理。
func (m *Manager) Get(uid int, id string, isAdmin bool) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return nil, err
	}
	if isAdmin {
		if err := m.ensureAllLoadedLocked(); err != nil {
			return nil, err
		}
	}
	j := m.jobs[id]
	if j == nil || (j.OwnerUID != uid && !isAdmin) {
		return nil, jobNotFound()
	}
	return cloneJob(j), nil
}

// Cancel 取消任务。queued/waiting_password 立即取消；running 只在解压阶段可取消。
func (m *Manager) Cancel(uid int, id string, isAdmin bool) (*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return nil, err
	}
	if isAdmin {
		if err := m.ensureAllLoadedLocked(); err != nil {
			return nil, err
		}
	}
	j := m.jobs[id]
	if j == nil || (j.OwnerUID != uid && !isAdmin) {
		return nil, jobNotFound()
	}
	switch j.State {
	case StateQueued, StateWaitingPassword:
		now := m.now().UTC()
		// 试库中取消：立即 cancelled，并让试库 goroutine 尽快退出（SPEC §8.1）。
		if cancel, ok := m.probing[id]; ok {
			cancel()
		}
		j.State = StateCancelled
		j.EndedAt = &now
		j.Progress = nil
		j.CurrentFile = nil
		j.Error = nil
		j.PasswordConflict = false
		j.ValidatePassword = false
		m.pruneHistoryLocked(j.OwnerUID)
		if err := m.persistLocked(j.OwnerUID); err != nil {
			return nil, err
		}
		m.wakeLocked()
		return cloneJob(j), nil
	case StateRunning:
		if j.Phase != nil && *j.Phase != string(extract.PhaseExtracting) {
			return nil, apperr.New(apperr.CodeJobStateConflict, "作业已进入落位阶段，无法取消", "等待作业完成")
		}
		cancel := m.running[id]
		if cancel == nil {
			return nil, apperr.New(apperr.CodeJobStateConflict, "作业当前不可取消", "稍后重试")
		}
		j.State = StateCancelling
		j.Progress = nil
		j.CurrentFile = nil
		cancel()
		if err := m.persistLocked(j.OwnerUID); err != nil {
			return nil, err
		}
		return cloneJob(j), nil
	case StateCancelling:
		return cloneJob(j), nil
	default:
		return nil, apperr.New(apperr.CodeJobStateConflict, "作业已结束，不能取消", "刷新任务列表")
	}
}

// Retry 复用同一 job id 重新入队，放到该用户队首。
func (m *Manager) Retry(ctx context.Context, uid int, id string, isAdmin bool) (*Job, error) {
	m.mu.Lock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		m.mu.Unlock()
		return nil, err
	}
	if isAdmin {
		if err := m.ensureAllLoadedLocked(); err != nil {
			m.mu.Unlock()
			return nil, err
		}
	}
	j := m.jobs[id]
	if j == nil || (j.OwnerUID != uid && !isAdmin) {
		m.mu.Unlock()
		return nil, jobNotFound()
	}
	if j.State != StateFailed && j.State != StateCancelled {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "只有失败或已取消的任务可以重试", "刷新任务列表")
	}
	if j.Kind == KindCompress {
		if j.PasswordSet && j.Password == "" {
			m.mu.Unlock()
			return nil, apperr.New(apperr.CodePasswordRequired, "加密压缩的密码未保留", "重新提交压缩任务并输入密码")
		}
		j.State = StateQueued
		j.Progress = nil
		j.CurrentFile = nil
		j.Error = nil
		j.Warnings = []Warning{}
		j.EndedAt = nil
		j.RetryAt = time.Time{}
		j.PartPath = ""
		j.Prepared = false
		j.Order = m.frontOrderLocked(j.OwnerUID)
		if err := m.persistLocked(j.OwnerUID); err != nil {
			m.mu.Unlock()
			return nil, err
		}
		m.wakeLocked()
		out := cloneJob(j)
		m.mu.Unlock()
		return out, nil
	}
	if m.svc == nil {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeInternal, "任务服务未配置", "反馈诊断信息")
	}
	if len(j.Source) == 0 {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "任务源文件信息缺失，无法重试", "重新提交任务")
	}
	if !paths.IsArchiveName(filepath.Base(j.Source[0])) {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "源文件已不是压缩包，无法重试", "重新提交任务")
	}
	if m.retrying[id] {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "任务正在重试", "稍后刷新")
	}
	m.retrying[id] = true
	owner := j.OwnerUID
	source := j.Source[0]
	destMode := j.DestMode
	destDir := j.DestDir
	m.mu.Unlock()

	defer func() {
		m.mu.Lock()
		delete(m.retrying, id)
		m.mu.Unlock()
	}()

	group, err := m.svc.Analyze(ctx, owner, source)
	if err != nil {
		code, msg := errorParts(err)
		ae := apperr.New(apperr.CodeJobStateConflict, "源文件已变化，无法重试："+msg, "重新提交任务")
		ae.Detail = code
		return nil, ae
	}
	dest := ""
	if destMode == "custom" {
		dest = destDir
	}
	base, err := m.svc.ResolveBase(ctx, owner, dest, group.First)
	if err != nil {
		_, msg := errorParts(err)
		return nil, apperr.New(apperr.CodeJobStateConflict, "目标目录不可用，无法重试："+msg, "检查目标目录")
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	j = m.jobs[id]
	if j == nil || j.OwnerUID != owner {
		return nil, jobNotFound()
	}
	if j.State != StateFailed && j.State != StateCancelled {
		return nil, apperr.New(apperr.CodeJobStateConflict, "任务状态已变化，无法重试", "刷新任务列表")
	}
	if other := m.findActiveLocked(owner, group.First); other != "" && other != j.ID {
		return nil, apperr.New(apperr.CodeJobStateConflict, "同组任务已在队列", "等待该任务完成")
	}
	j.Group = &group
	j.Source = append([]string(nil), group.Members...)
	j.Name = group.PackageName
	j.Volumes = volumesOf(group)
	j.BaseDir = base
	j.State = StateQueued
	j.Phase = nil
	j.Progress = nil
	j.CurrentFile = nil
	j.Error = nil
	j.Warnings = []Warning{}
	j.Dest = nil
	j.Deleted = nil
	j.EndedAt = nil
	j.PasswordTried = 0
	j.Prepared = false
	j.PasswordTouched = false
	j.ValidatePassword = false
	j.PasswordConflict = false
	j.RetryAt = time.Time{}
	j.LandingDev = 0
	j.LandingIno = 0
	j.LandingHasID = false
	j.Order = m.frontOrderLocked(owner)
	if err := m.persistLocked(j.OwnerUID); err != nil {
		return nil, err
	}
	m.wakeLocked()
	return cloneJob(j), nil
}

// Reorder 只重排本人的 queued/waiting_password；出现其它状态返回 ORDER_FIXED。
func (m *Manager) Reorder(uid int, order []string) ([]*Job, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return nil, err
	}
	seen := make(map[string]bool, len(order))
	for _, id := range order {
		if seen[id] {
			return nil, orderFixed()
		}
		seen[id] = true
		j := m.jobs[id]
		if j == nil || j.OwnerUID != uid {
			return nil, orderFixed()
		}
		if !j.State.Reorderable() {
			return nil, orderFixed()
		}
	}
	var rest []*Job
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j == nil || seen[id] {
			continue
		}
		if j.State.Reorderable() {
			rest = append(rest, j)
		}
	}
	sort.SliceStable(rest, func(i, k int) bool {
		if rest[i].Order != rest[k].Order {
			return rest[i].Order < rest[k].Order
		}
		return rest[i].ID < rest[k].ID
	})
	n := 1
	for _, id := range order {
		m.jobs[id].Order = n
		n++
	}
	for _, j := range rest {
		j.Order = n
		n++
	}
	if err := m.persistLocked(uid); err != nil {
		return nil, err
	}
	m.wakeLocked()
	var out []*Job
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j != nil && j.State.Reorderable() {
			out = append(out, cloneJob(j))
		}
	}
	sortJobs(out)
	return out, nil
}

// ClearFinished 删除终态记录；scope=all 仅管理员。
func (m *Manager) ClearFinished(uid int, scope string, isAdmin bool) (int, error) {
	if scope == "" {
		scope = "mine"
	}
	if scope != "mine" && scope != "all" {
		return 0, apperr.New(apperr.CodeInvalidRequest, "scope 只能是 mine 或 all", "重新提交")
	}
	if scope == "all" && !isAdmin {
		return 0, apperr.New(apperr.CodeACLDenied, "只有管理员可以清空全部历史", "使用 scope=mine")
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	uids := []int{uid}
	if scope == "all" {
		uids = m.allUserIDsLocked()
	}
	removed := 0
	for _, u := range uids {
		if err := m.ensureLoadedLocked(u); err != nil {
			return removed, err
		}
		kept := make([]string, 0, len(m.userJobs[u]))
		for _, id := range m.userJobs[u] {
			j := m.jobs[id]
			if j == nil {
				continue
			}
			if j.State.Terminal() {
				delete(m.jobs, id)
				removed++
				continue
			}
			kept = append(kept, id)
		}
		m.userJobs[u] = kept
		if err := m.persistLocked(u); err != nil {
			return removed, err
		}
	}
	return removed, nil
}

func (m *Manager) ensureLoadedLocked(uid int) error {
	if m.loaded[uid] {
		return nil
	}
	if m.st == nil {
		m.loaded[uid] = true
		return nil
	}
	var f jobsFile
	found, err := m.st.ReadJSON(strconv.Itoa(uid), store.FileJobs, &f)
	if err != nil {
		// 损坏分片隔离后从空历史继续；原文件保留为 jobs.json.bad-<时间戳>。
		var corrupt *store.CorruptError
		if errors.As(err, &corrupt) {
			backup, qerr := m.st.Quarantine(strconv.Itoa(uid), store.FileJobs)
			if qerr == nil {
				slog.Warn("任务分片损坏，已隔离", "uid", uid, "backup", backup)
				m.loaded[uid] = true
				return nil
			}
		}
		return apperr.Wrap(err, "读取任务分片失败")
	}
	m.loaded[uid] = true
	if !found {
		return nil
	}
	for _, rec := range f.Jobs {
		j := fromRecord(rec)
		if j.ID == "" {
			continue
		}
		m.jobs[j.ID] = j
		m.userJobs[uid] = append(m.userJobs[uid], j.ID)
	}
	sort.SliceStable(m.userJobs[uid], func(i, k int) bool {
		a := m.jobs[m.userJobs[uid][i]]
		b := m.jobs[m.userJobs[uid][k]]
		if a.Order != b.Order {
			return a.Order < b.Order
		}
		return a.CreatedAt.Before(b.CreatedAt)
	})
	return nil
}

func (m *Manager) ensureAllLoadedLocked() error {
	for _, uid := range m.allUserIDsLocked() {
		if err := m.ensureLoadedLocked(uid); err != nil {
			return err
		}
	}
	return nil
}

func (m *Manager) persistLocked(uid int) error {
	if m.st == nil {
		return nil
	}
	f := jobsFile{Version: jobsFileVersion, Jobs: make([]jobRecord, 0, len(m.userJobs[uid]))}
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		f.Jobs = append(f.Jobs, toRecord(j))
	}
	if err := m.st.WriteJSON(strconv.Itoa(uid), store.FileJobs, f); err != nil {
		slog.Error("写任务分片失败", "uid", uid, "err", err)
		return apperr.Wrap(err, "保存任务失败")
	}
	return nil
}

func (m *Manager) findActiveLocked(uid int, first string) string {
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j != nil && j.State.Active() && j.Group != nil && j.Group.First == first {
			return id
		}
	}
	return ""
}

func (m *Manager) nextOrderLocked(uid int) int {
	max := 0
	for _, id := range m.userJobs[uid] {
		if j := m.jobs[id]; j != nil && j.Order > max {
			max = j.Order
		}
	}
	return max + 1
}

func (m *Manager) frontOrderLocked(uid int) int {
	min := 0
	found := false
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		if j.State.Reorderable() {
			if !found || j.Order < min {
				min = j.Order
				found = true
			}
		}
	}
	if !found {
		for _, id := range m.userJobs[uid] {
			if j := m.jobs[id]; j != nil {
				if min == 0 || j.Order < min {
					min = j.Order
				}
			}
		}
	}
	return min - 1
}

func (m *Manager) allUserIDsLocked() []int {
	seen := make(map[int]bool)
	var out []int
	for uid := range m.userJobs {
		if !seen[uid] {
			seen[uid] = true
			out = append(out, uid)
		}
	}
	if m.st != nil {
		entries, err := os.ReadDir(filepath.Join(m.st.Root(), "users"))
		if err == nil {
			for _, e := range entries {
				if !e.IsDir() {
					continue
				}
				uid, err := strconv.Atoi(e.Name())
				if err != nil || uid <= 0 || seen[uid] {
					continue
				}
				seen[uid] = true
				out = append(out, uid)
			}
		}
	}
	sort.Ints(out)
	return out
}

func (m *Manager) wakeLocked() {
	select {
	case m.wake <- struct{}{}:
	default:
	}
}

func removeIDs(list, remove []string) []string {
	drop := make(map[string]bool, len(remove))
	for _, id := range remove {
		drop[id] = true
	}
	out := list[:0]
	for _, id := range list {
		if !drop[id] {
			out = append(out, id)
		}
	}
	return out
}

func sortJobs(jobs []*Job) {
	sort.SliceStable(jobs, func(i, k int) bool {
		a, b := jobs[i], jobs[k]
		aa, ba := a.State.Active(), b.State.Active()
		if aa != ba {
			return aa
		}
		if aa {
			if a.OwnerUID != b.OwnerUID {
				return a.OwnerUID < b.OwnerUID
			}
			if a.Order != b.Order {
				return a.Order < b.Order
			}
			return a.ID < b.ID
		}
		at, bt := a.EndedAt, b.EndedAt
		switch {
		case at == nil && bt == nil:
			return a.ID < b.ID
		case at == nil:
			return false
		case bt == nil:
			return true
		case !at.Equal(*bt):
			return at.After(*bt)
		default:
			return a.ID < b.ID
		}
	})
}

func encodeCursor(j *Job) string {
	t := "0001-01-01T00:00:00Z"
	if j.EndedAt != nil {
		t = j.EndedAt.UTC().Format(time.RFC3339Nano)
	}
	return base64.RawURLEncoding.EncodeToString([]byte(t + "|" + j.ID))
}

func decodeCursor(s string) (string, error) {
	b, err := base64.RawURLEncoding.DecodeString(s)
	if err != nil {
		return "", err
	}
	parts := strings.SplitN(string(b), "|", 2)
	if len(parts) != 2 || parts[1] == "" {
		return "", fmt.Errorf("bad cursor")
	}
	return parts[1], nil
}

func jobNotFound() error {
	return apperr.New(apperr.CodeJobNotFound, "任务不存在", "刷新任务列表")
}

func orderFixed() error {
	return apperr.New(apperr.CodeOrderFixed, "只能调整排队中的任务", "刷新任务列表后重试")
}
