package job

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strconv"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/compress"
	"easyzip/internal/engine"
	"easyzip/internal/extract"
	"easyzip/internal/password"
)

func (m *Manager) loop() {
	defer m.wg.Done()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	for {
		select {
		case <-m.ctx.Done():
			return
		case <-m.wake:
		case <-ticker.C:
		}
		m.dispatch()
		m.checkStalled()
	}
}

// dispatch 在有空槽时按用户轮转取 queued 任务。一个任务从解压到落位、删源
// 全程占一个槽（SPEC §8.1）；试库不占槽，由 probeGate 全局串行。
func (m *Manager) dispatch() {
	for {
		m.mu.Lock()
		if m.stopping || m.ctx == nil {
			m.mu.Unlock()
			return
		}
		// 没有空槽时不消费轮转名额，否则会打乱用户间轮转。
		rr := m.rr
		j := m.pickNextLocked()
		if j == nil {
			m.mu.Unlock()
			return
		}
		if m.needsProbeLocked(j) {
			ctx := m.startProbeLocked(j)
			m.wg.Add(1)
			m.mu.Unlock()
			go m.probe(ctx, j.ID)
			continue
		}
		if len(m.running) >= m.concurrency {
			// 没有空槽时不消费轮转名额，否则会打乱用户间轮转。
			m.rr = rr
			m.mu.Unlock()
			return
		}
		ctx := m.startRunLocked(j)
		m.wg.Add(1)
		m.mu.Unlock()
		go m.run(ctx, j.ID)
	}
}

func (m *Manager) pickNextLocked() *Job {
	ready := func(j *Job) bool {
		if j == nil || j.State != StateQueued || !m.readyLocked(j) {
			return false
		}
		_, busy := m.probing[j.ID]
		return !busy
	}
	users := make([]int, 0)
	for uid, ids := range m.userJobs {
		for _, id := range ids {
			if ready(m.jobs[id]) {
				users = append(users, uid)
				break
			}
		}
	}
	if len(users) == 0 {
		return nil
	}
	sort.Ints(users)
	uid := users[m.rr%len(users)]
	m.rr++
	var best *Job
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if !ready(j) {
			continue
		}
		if best == nil || j.Order < best.Order || (j.Order == best.Order && j.ID < best.ID) {
			best = j
		}
	}
	return best
}

// needsProbeLocked 报告任务是否要先试库解析密码。只有可能带密码的格式
// 才探测，避免为 tar.gz 这类没有归档级密码的包白列一遍目录。
func (m *Manager) needsProbeLocked(j *Job) bool {
	if m.pw == nil || j.Prepared {
		return false
	}
	if !j.TryVault && !j.ValidatePassword {
		return false
	}
	return engine.MayBeEncrypted(firstVolume(j))
}

func firstVolume(j *Job) string {
	if j.Group != nil {
		return j.Group.First
	}
	if len(j.Source) > 0 {
		return j.Source[0]
	}
	return ""
}

// startProbeLocked 登记试库。任务保持 queued：试库不占解压槽，SPEC §8.3
// 的 queued → waiting_password / running 都由试库结果和槽位决定。
// probing 标记阻止 dispatcher 重复派发同一任务。
func (m *Manager) startProbeLocked(j *Job) context.Context {
	now := m.now().UTC()
	j.LastProgressAt = now
	j.TempSize = 0
	j.TempSampledAt = now
	ctx, cancel := context.WithCancel(m.ctx)
	m.probing[j.ID] = cancel
	return ctx
}

// startRunLocked 占用一个解压槽并复位本次尝试的执行期字段。
func (m *Manager) startRunLocked(j *Job) context.Context {
	now := m.now().UTC()
	j.State = StateRunning
	if j.StartedAt == nil {
		j.StartedAt = &now
	}
	j.Attempts++
	j.RetryAt = time.Time{}
	j.Phase = nil
	j.Progress = nil
	j.CurrentFile = nil
	// 每次开始执行都是全新尝试：清掉上一次尝试的落点、已删清单与告警。
	// 压缩作业的目标路径在入队时已确定，保留给运行详情展示。
	if j.Kind != KindCompress {
		j.Dest = nil
	}
	j.Deleted = nil
	j.Warnings = []Warning{}
	j.ValidatePassword = false
	j.PasswordConflict = false
	j.LastProgressAt = now
	j.TempSize = 0
	j.TempSampledAt = now
	j.LandingDev = 0
	j.LandingIno = 0
	j.LandingHasID = false
	ctx, cancel := context.WithCancel(m.ctx)
	m.running[j.ID] = cancel
	if err := m.persistLocked(j.OwnerUID); err != nil {
		slog.Warn("任务启动时写分片失败", "job", j.ID, "err", err)
	}
	return ctx
}

func (m *Manager) readyLocked(j *Job) bool {
	return j.RetryAt.IsZero() || !m.now().Before(j.RetryAt)
}

// checkStalled 终止 30 分钟没有任何阶段、进度、落点或删源进展的任务。
// 引擎没有进度回调时（如 bsdtar），用临时目录或压缩半成品的字节数增长作为进展信号。
// 目录遍历在锁外进行，避免大包采样阻塞任务表读写。
// 用户取消优先：已进入 cancelling 的任务不因看门狗改写错误码。
func (m *Manager) checkStalled() {
	type pending struct {
		id   string
		base string
		part string
	}
	m.mu.Lock()
	if m.stopping || m.stallTimeout <= 0 {
		m.mu.Unlock()
		return
	}
	now := m.now()
	var samples []pending
	for id := range m.running {
		j := m.jobs[id]
		if j == nil || j.LastProgressAt.IsZero() || m.stalled[id] {
			continue
		}
		if now.Sub(j.LastProgressAt) >= m.tempSample && now.Sub(j.TempSampledAt) >= m.tempSample {
			if j.Kind == KindCompress {
				if j.PartPath != "" {
					samples = append(samples, pending{id: id, part: j.PartPath})
				}
			} else {
				samples = append(samples, pending{id: id, base: j.BaseDir})
			}
		}
	}
	m.mu.Unlock()

	sizes := make(map[string]int64, len(samples))
	for _, s := range samples {
		if s.part != "" {
			sizes[s.id] = compress.PartSize(s.part)
		} else {
			sizes[s.id] = extract.TempSize(s.base, s.id)
		}
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if m.stopping {
		return
	}
	now = m.now()
	for _, s := range samples {
		j := m.jobs[s.id]
		if j == nil || m.stalled[s.id] {
			continue
		}
		applyTempSample(j, sizes[s.id], now)
	}
	m.stallLocked(now, m.running, "任务长时间无进展，终止")
	m.stallLocked(now, m.probing, "任务试库长时间无进展，终止")
}

// stallLocked 对一组工作中的任务套用同一个 30 分钟无进展判定。
func (m *Manager) stallLocked(now time.Time, work map[string]context.CancelFunc, message string) {
	for id, cancel := range work {
		j := m.jobs[id]
		if j == nil || j.LastProgressAt.IsZero() || m.stalled[id] {
			continue
		}
		if now.Sub(j.LastProgressAt) < m.stallTimeout {
			continue
		}
		m.stalled[id] = true
		slog.Warn(message, "job", id, "stalledFor", now.Sub(j.LastProgressAt))
		cancel()
	}
}

// probe 在解压槽之外解析密码：先试显式密码，再按试库顺序验证候选。
// 候选验证由 password.Service 全局串行；加密探测可以并发。命中或确认
// 未加密后任务仍保持 queued，等 dispatch 分到解压槽再开始解压。
// 全败转 waiting_password；补密码时即使关掉自动试库也先验证显式密码。
func (m *Manager) probe(ctx context.Context, id string) {
	defer m.wg.Done()

	m.mu.Lock()
	j := m.jobs[id]
	if j == nil || m.pw == nil {
		m.finishProbingLocked(id)
		m.mu.Unlock()
		return
	}
	owner := j.OwnerUID
	explicit := j.Password
	tryVault := j.TryVault
	vaultCategories := append([]string(nil), j.VaultCategories...)
	// passwordTried 在本作业内累加（SPEC §8.3）；本次进度从既有值继续。
	triedBase := j.PasswordTried
	var sources []string
	if j.Group != nil && len(j.Group.Members) > 0 {
		sources = append(sources, j.Group.Members...)
	} else {
		sources = append(sources, j.Source...)
	}
	pw := m.pw
	access := m.access
	m.mu.Unlock()

	if len(sources) == 0 || sources[0] == "" {
		m.failProbe(id, apperr.New(apperr.CodeInternal, "任务缺少源文件信息", "重新提交任务"))
		return
	}
	// 与解压一样，碰归档前先过 paths.Guard 与平台读权限判定。卷组成员
	// 一并授权，因为列表/测试可能跨卷读取。Submit 已授权过入口，但重启
	// 恢复后的任务不能依赖旧授权，绝不 fail-open。
	if access == nil {
		m.failProbe(id, apperr.New(apperr.CodeInternal, "授权服务未配置", "反馈诊断信息"))
		return
	}
	results, err := access.CheckPaths(ctx, owner, authz.OpRead, sources...)
	if err != nil || len(results) != len(sources) {
		if ctx.Err() != nil {
			m.finishProbeOnly(id)
			return
		}
		if err != nil {
			m.failProbe(id, err)
		} else {
			m.failProbe(id, apperr.New(apperr.CodeInternal, "源文件授权结果异常", "反馈诊断信息"))
		}
		return
	}
	for i := range results {
		if results[i].Err != nil {
			m.failProbe(id, results[i].Err)
			return
		}
	}
	if results[0].Path == "" {
		m.failProbe(id, apperr.New(apperr.CodeInternal, "源文件授权结果异常", "反馈诊断信息"))
		return
	}
	archive := results[0].Path

	res, err := pw.Try(ctx, password.Request{
		UID:        strconv.Itoa(owner),
		Archive:    archive,
		Explicit:   explicit,
		Auto:       tryVault,
		Categories: vaultCategories,
		Progress: func(tried, total int, c password.Candidate) {
			m.mu.Lock()
			if cur := m.jobs[id]; cur != nil {
				cur.PasswordTried = triedBase + tried
				cur.LastProgressAt = m.now()
			}
			m.mu.Unlock()
		},
	})

	m.mu.Lock()
	defer m.mu.Unlock()
	defer m.finishProbingLocked(id)
	cur := m.jobs[id]
	if cur == nil {
		return
	}
	stalled := m.stalled[id]
	delete(m.stalled, id)
	if m.stopping {
		return
	}
	// 取消已由 Cancel 落盘，试库结果不再覆盖。
	if cur.State == StateCancelled || cur.State == StateCancelling {
		return
	}
	now := m.now().UTC()
	if stalled {
		cur.State = StateFailed
		cur.EndedAt = &now
		cur.Progress = nil
		cur.CurrentFile = nil
		cur.ValidatePassword = false
		cur.PasswordConflict = false
		cur.Error = &Error{
			Code:    string(apperr.CodeStalled),
			Message: "任务长时间无进展，已终止",
			Hint:    "重试任务",
		}
		m.pruneHistoryLocked(cur.OwnerUID)
		if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
			slog.Warn("任务试库停滞时写分片失败", "job", id, "err", persistErr)
		}
		m.wakeLocked()
		return
	}
	if err != nil && ctx.Err() != nil {
		// 用户取消或进程退出：取消已落盘；停止交给重启恢复收敛。
		return
	}
	if err != nil {
		// 试库无法判断（损坏、缺卷、权限等）：保留显式密码，交给解压阶段
		// 按统一顺序归因，避免把带密码的 data error 误归成 CORRUPT。
		cur.Prepared = true
		cur.ValidatePassword = false
		cur.State = StateQueued
	} else {
		switch {
		case res.NotEncrypted:
			cur.Prepared = true
			cur.ValidatePassword = false
			// 保留用户显式密码：加密探测可能漏判（如只有 unrar 的 RAR），
			// 清空会让手动密码永远到不了解压；有密码时 precheck 会强制走
			// 7zz，对未加密包也是正确路径。
			cur.PasswordTried = triedBase + res.Tried
			cur.State = StateQueued
		case res.Hit != nil:
			cur.Prepared = true
			cur.ValidatePassword = false
			cur.Password = res.Hit.Password
			cur.PasswordTouched = true
			cur.PasswordTried = triedBase + res.Tried
			cur.State = StateQueued
		case res.AllFailed:
			cur.ValidatePassword = false
			cur.State = StateWaitingPassword
			cur.PasswordTried = triedBase + res.Tried
			cur.Phase = nil
			cur.Progress = nil
			cur.CurrentFile = nil
			cur.Error = nil
		}
	}
	if cur.State == StateQueued {
		cur.Phase = nil
		cur.Progress = nil
		cur.CurrentFile = nil
		cur.Error = nil
		cur.PasswordConflict = false
		cur.RetryAt = time.Time{}
	}
	if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
		slog.Warn("任务试库结束时写分片失败", "job", id, "err", persistErr)
	}
	m.wakeLocked()
}

// failProbe 在试库前置检查失败时按失败收敛任务；不碰归档与临时目录。
func (m *Manager) failProbe(id string, err error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.finishProbingLocked(id)
	cur := m.jobs[id]
	if cur == nil || m.stopping {
		return
	}
	if cur.State == StateCancelled || cur.State == StateCancelling {
		return
	}
	now := m.now().UTC()
	cur.State = StateFailed
	cur.EndedAt = &now
	cur.Progress = nil
	cur.CurrentFile = nil
	cur.ValidatePassword = false
	cur.PasswordConflict = false
	cur.Error = jobError(err)
	removeJobTemp(cur)
	m.pruneHistoryLocked(cur.OwnerUID)
	if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
		slog.Warn("任务试库前置检查失败时写分片失败", "job", id, "err", persistErr)
	}
	m.wakeLocked()
}

// finishProbeOnly 只释放试库登记，不改任务状态（取消与停止已自行落盘）。
func (m *Manager) finishProbeOnly(id string) {
	m.mu.Lock()
	m.finishProbingLocked(id)
	m.mu.Unlock()
}

func applyTempSample(j *Job, size int64, now time.Time) bool {
	grew := size > j.TempSize
	j.TempSize = size
	j.TempSampledAt = now
	if grew {
		j.LastProgressAt = now
	}
	return grew
}

// finishRunningLocked 释放运行槽。
func (m *Manager) finishRunningLocked(id string) {
	delete(m.running, id)
}

func (m *Manager) finishProbingLocked(id string) {
	delete(m.probing, id)
}

// progressCallback 返回解压与压缩共用的进度写入器。
func (m *Manager) progressCallback(id string) func(engine.Progress) {
	return func(p engine.Progress) {
		m.mu.Lock()
		if cur := m.jobs[id]; cur != nil {
			cur.LastProgressAt = m.now()
			// Percent < 0 表示引擎只有文字、没有百分比；不伪造进度。
			if p.Percent < 0 {
				cur.Progress = nil
			} else {
				cur.Progress = &Progress{Percent: p.Percent}
			}
		}
		m.mu.Unlock()
	}
}

func (m *Manager) run(ctx context.Context, id string) {
	defer m.wg.Done()

	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		m.finishRunningLocked(id)
		m.mu.Unlock()
		return
	}
	if j.Kind == KindCompress {
		m.mu.Unlock()
		m.runCompress(ctx, id)
		return
	}
	req := extract.Request{
		JobID:        j.ID,
		UID:          j.OwnerUID,
		DestDir:      j.BaseDir,
		Password:     j.Password,
		Encoding:     j.Encoding,
		DisableSmart: !j.SmartExtract,
		DeleteSource: j.DeleteSource,
		OnPhase: func(p extract.Phase) {
			m.mu.Lock()
			if cur := m.jobs[id]; cur != nil {
				cur.Phase = phaseString(p)
				cur.LastProgressAt = m.now()
				if err := m.persistLocked(cur.OwnerUID); err != nil {
					slog.Warn("写任务阶段失败", "job", id, "err", err)
				}
			}
			m.mu.Unlock()
		},
		OnTarget: func(target string, dev, ino uint64, hasID bool) {
			m.mu.Lock()
			if cur := m.jobs[id]; cur != nil {
				v := target
				cur.Dest = &v
				cur.LandingDev = dev
				cur.LandingIno = ino
				cur.LandingHasID = hasID
				cur.LastProgressAt = m.now()
				if err := m.persistLocked(cur.OwnerUID); err != nil {
					slog.Warn("写任务落点失败", "job", id, "err", err)
				}
			}
			m.mu.Unlock()
		},
		OnDeleted: func(path string) {
			m.mu.Lock()
			if cur := m.jobs[id]; cur != nil {
				cur.Deleted = append(cur.Deleted, path)
				cur.LastProgressAt = m.now()
				if err := m.persistLocked(cur.OwnerUID); err != nil {
					slog.Warn("写已删源清单失败", "job", id, "err", err)
				}
			}
			m.mu.Unlock()
		},
		OnProgress: m.progressCallback(id),
	}
	if j.Group != nil {
		req.Source = j.Group.First
		req.Group = j.Group
	} else if len(j.Source) > 0 {
		req.Source = j.Source[0]
	}
	passwordTouched := j.PasswordTouched
	m.mu.Unlock()

	if req.Source == "" {
		m.mu.Lock()
		cur := m.jobs[id]
		m.finishRunningLocked(id)
		if cur != nil && !m.stopping {
			now := m.now().UTC()
			cur.State = StateFailed
			cur.EndedAt = &now
			cur.Error = &Error{Code: string(apperr.CodeInternal), Message: "任务缺少源文件信息", Hint: "重新提交任务"}
			m.pruneHistoryLocked(cur.OwnerUID)
			_ = m.persistLocked(cur.OwnerUID)
			m.wakeLocked()
		}
		m.mu.Unlock()
		return
	}

	res, err := m.svc.Extract(ctx, req)
	if (err == nil || res.Target != "") && req.Password != "" && !passwordTouched {
		m.recordPasswordUse(req.UID, req.Password)
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	m.finishRunningLocked(id)
	cur := m.jobs[id]
	if cur == nil {
		return
	}
	stalled := m.stalled[id]
	delete(m.stalled, id)
	// 进程正在退出：状态交给 T9 的启动恢复收敛，避免把 running 误写成 cancelled。
	if m.stopping {
		return
	}
	now := m.now().UTC()
	// 取消请求已把状态置为 cancelling：进程退出后按状态机收敛为 cancelled，
	// 即使引擎恰好以 0 退出也不改写为 done。
	if cur.State == StateCancelling {
		cur.State = StateCancelled
		cur.EndedAt = &now
		cur.Progress = nil
		cur.CurrentFile = nil
		cur.Error = nil
		m.pruneHistoryLocked(cur.OwnerUID)
		if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
			slog.Warn("任务取消时写分片失败", "job", id, "err", persistErr)
		}
		m.wakeLocked()
		return
	}
	// 落位已经完成：后续删源失败、中断或停滞只记 done + 告警，
	// 不把已经产出的成品判失败（SPEC §8.1、§6.9）。
	if err != nil && res.Target != "" {
		cur.State = StateDone
		cur.EndedAt = &now
		cur.Dest = &res.Target
		cur.Error = nil
		cur.Progress = nil
		cur.CurrentFile = nil
		if len(res.Deleted) > 0 {
			cur.Deleted = append([]string(nil), res.Deleted...)
		}
		cur.Warnings = warningsOf(res.Warnings)
		addWarningOnce(cur, extract.WarningSourceDeleteInterrupted, "落位已完成，删源未完成")
		m.pruneHistoryLocked(cur.OwnerUID)
		if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
			slog.Warn("任务删源中断时写分片失败", "job", id, "err", persistErr)
		}
		m.wakeLocked()
		return
	}
	// 看门狗已终止任务且没有落位产物：判失败。
	if stalled {
		cur.State = StateFailed
		cur.EndedAt = &now
		cur.Progress = nil
		cur.CurrentFile = nil
		cur.Error = &Error{
			Code:    string(apperr.CodeStalled),
			Message: "任务长时间无进展，已终止",
			Hint:    "重试任务",
		}
		m.pruneHistoryLocked(cur.OwnerUID)
		if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
			slog.Warn("任务停滞时写分片失败", "job", id, "err", persistErr)
		}
		m.wakeLocked()
		return
	}
	switch {
	case err == nil:
		cur.State = StateDone
		if res.EncodingFixed > 0 {
			slog.Info("解压完成并修复文件名编码", "job", id, "encoding", res.Encoding, "fixed", res.EncodingFixed)
		}
		cur.EndedAt = &now
		cur.Progress = nil
		cur.CurrentFile = nil
		if res.Target != "" {
			cur.Dest = &res.Target
		}
		cur.Deleted = append([]string(nil), res.Deleted...)
		cur.Warnings = warningsOf(res.Warnings)
	case isCancelled(ctx, err):
		cur.State = StateCancelled
		cur.EndedAt = &now
		cur.Progress = nil
		cur.CurrentFile = nil
	case isPassword(err):
		// 密码类失败转 waiting_password，保留 jobId 与队列位置。
		// 已试库的任务不重复计数；未试库时只计显式密码这一条。
		// 试库命中的密码在整套解压时仍报密码错，可能是密码与数据错误
		// 叠加（SPEC §6.4），用 PasswordConflict 让 UI 显示双命中文案。
		cur.State = StateWaitingPassword
		cur.PasswordConflict = cur.Prepared && cur.Password != ""
		cur.ValidatePassword = false
		if !cur.Prepared && cur.Password != "" {
			cur.PasswordTried++
		}
		cur.Phase = nil
		cur.Progress = nil
		cur.CurrentFile = nil
		cur.Error = nil
		removeJobTemp(cur)
	default:
		if cur.Attempts < 2 && isTransient(err) {
			// 临时 IO / 文件占用类错误：延迟 2 秒从零重来一次（SPEC §8.2）。
			cur.State = StateQueued
			cur.RetryAt = now.Add(m.retryDelay)
			cur.Progress = nil
			cur.CurrentFile = nil
			cur.Dest = nil
			cur.Deleted = nil
			cur.Warnings = []Warning{}
			cur.Prepared = false
			cur.PasswordTouched = false
			cur.ValidatePassword = false
			cur.PasswordConflict = false
			cur.LandingDev = 0
			cur.LandingIno = 0
			cur.LandingHasID = false
			cur.Error = nil
		} else {
			cur.State = StateFailed
			cur.EndedAt = &now
			cur.Progress = nil
			cur.CurrentFile = nil
			cur.Error = jobError(err)
		}
	}
	if cur.State.Terminal() {
		m.pruneHistoryLocked(cur.OwnerUID)
	}
	if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
		slog.Warn("任务结束时写分片失败", "job", id, "err", persistErr)
	}
	m.wakeLocked()
}

func isCancelled(ctx context.Context, err error) bool {
	if ctx.Err() != nil {
		return true
	}
	var ae *apperr.Error
	return errors.As(err, &ae) && ae.Code == apperr.CodeJobCancelled
}

func isPassword(err error) bool {
	var ae *apperr.Error
	if !errors.As(err, &ae) {
		return false
	}
	return ae.Code == apperr.CodePasswordRequired || ae.Code == apperr.CodePasswordWrong
}

// isTransient 只认临时 IO 与文件占用类错误，避免把损坏、缺卷、密码错
// 等确定性失败自动重跑。
func isTransient(err error) bool {
	if err == nil {
		return false
	}
	text := strings.ToLower(err.Error())
	var ae *apperr.Error
	if errors.As(err, &ae) {
		text += " " + strings.ToLower(ae.Detail)
	}
	for _, key := range []string{
		"resource temporarily unavailable",
		"device or resource busy",
		"too many open files",
		"no file descriptors available",
		"ebusy", "eagain", "enfile", "emfile",
	} {
		if strings.Contains(text, key) {
			return true
		}
	}
	return false
}

func jobError(err error) *Error {
	var ae *apperr.Error
	if errors.As(err, &ae) {
		return &Error{Code: string(ae.Code), Message: ae.Message, Hint: ae.Hint}
	}
	return &Error{
		Code:    string(apperr.CodeEngineFailed),
		Message: "解压失败",
		Hint:    "查看应用日志或反馈诊断信息",
	}
}

func warningsOf(in []extract.Warning) []Warning {
	out := make([]Warning, 0, len(in))
	for _, w := range in {
		out = append(out, Warning{Code: w.Code, Message: w.Message, Path: w.Path})
	}
	return out
}
