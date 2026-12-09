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
		if m.stopping || m.waiting || m.ctx == nil {
			m.mu.Unlock()
			return
		}
		// 已有任务在试库时，先跑不需要试库的排队任务，解压阶段照常并发。
		rr := m.rr
		j := m.pickNextLocked(len(m.probing) > 0)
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

func (m *Manager) pickNextLocked(skipProbe bool) *Job {
	ready := func(j *Job) bool {
		if j == nil || j.State != StateQueued || !m.readyLocked(j) {
			return false
		}
		return !(skipProbe && m.needsProbeLocked(j))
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
	if m.pw == nil || !j.TryVault || j.Prepared {
		return false
	}
	archive := ""
	if j.Group != nil {
		archive = j.Group.First
	} else if len(j.Source) > 0 {
		archive = j.Source[0]
	}
	return engine.MayBeEncrypted(archive)
}

// startProbeLocked 把任务标记为 running 并登记试库；不占解压槽。
// 试库阶段不写 phase，崩溃恢复按 running + 空 phase 判 INTERRUPTED。
func (m *Manager) startProbeLocked(j *Job) context.Context {
	now := m.now().UTC()
	j.State = StateRunning
	if j.StartedAt == nil {
		j.StartedAt = &now
	}
	j.Phase = nil
	j.Progress = nil
	j.CurrentFile = nil
	j.Error = nil
	j.PasswordTried = 0
	j.LastProgressAt = now
	j.TempSize = 0
	j.TempSampledAt = now
	ctx, cancel := context.WithCancel(m.ctx)
	if m.workCountLocked() == 0 {
		m.idleCh = make(chan struct{})
	}
	m.probing[j.ID] = cancel
	if err := m.persistLocked(j.OwnerUID); err != nil {
		slog.Warn("任务试库时写分片失败", "job", j.ID, "err", err)
	}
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
	j.Dest = nil
	j.Deleted = nil
	j.Warnings = []Warning{}
	j.LastProgressAt = now
	j.TempSize = 0
	j.TempSampledAt = now
	j.LandingDev = 0
	j.LandingIno = 0
	j.LandingHasID = false
	ctx, cancel := context.WithCancel(m.ctx)
	if m.workCountLocked() == 0 {
		m.idleCh = make(chan struct{})
	}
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
// 引擎没有进度回调时（如 bsdtar），用临时目录字节数增长作为进展信号。
// 目录遍历在锁外进行，避免大包采样阻塞任务表读写。
// 用户取消优先：已进入 cancelling 的任务不因看门狗改写错误码。
func (m *Manager) checkStalled() {
	type pending struct {
		id   string
		base string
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
			samples = append(samples, pending{id: id, base: j.BaseDir})
		}
	}
	m.mu.Unlock()

	sizes := make(map[string]int64, len(samples))
	for _, s := range samples {
		sizes[s.id] = extract.TempSize(s.base, s.id)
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
	for id, cancel := range m.running {
		j := m.jobs[id]
		if j == nil || j.LastProgressAt.IsZero() || m.stalled[id] {
			continue
		}
		if now.Sub(j.LastProgressAt) < m.stallTimeout {
			continue
		}
		m.stalled[id] = true
		slog.Warn("任务长时间无进展，终止", "job", id, "stalledFor", now.Sub(j.LastProgressAt))
		cancel()
	}
	for id, cancel := range m.probing {
		j := m.jobs[id]
		if j == nil || j.LastProgressAt.IsZero() || m.stalled[id] {
			continue
		}
		if now.Sub(j.LastProgressAt) < m.stallTimeout {
			continue
		}
		m.stalled[id] = true
		slog.Warn("任务试库长时间无进展，终止", "job", id, "stalledFor", now.Sub(j.LastProgressAt))
		cancel()
	}
}

// probe 在解压槽之外解析密码：先试显式密码，再按试库顺序验证候选。
// probeGate 保证同一时刻只有一个任务真正试库；命中或确认未加密后任务
// 回到队列，等 dispatch 分到解压槽再开始解压。全败转 waiting_password。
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
	archive := ""
	if j.Group != nil {
		archive = j.Group.First
	} else if len(j.Source) > 0 {
		archive = j.Source[0]
	}
	pw := m.pw
	m.mu.Unlock()

	var res password.Result
	var err error
	select {
	case m.probeGate <- struct{}{}:
		res, err = pw.Try(ctx, password.Request{
			UID:      strconv.Itoa(owner),
			Archive:  archive,
			Explicit: explicit,
			Auto:     true,
			Progress: func(tried, total int, c password.Candidate) {
				m.mu.Lock()
				if cur := m.jobs[id]; cur != nil {
					cur.PasswordTried = tried
					cur.LastProgressAt = m.now()
				}
				m.mu.Unlock()
			},
		})
		<-m.probeGate
	case <-ctx.Done():
		err = ctx.Err()
	}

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
		// 试库无法判断（损坏、缺卷、权限等）：交给解压阶段按统一顺序归因。
		cur.Prepared = true
		cur.Password = ""
		cur.State = StateQueued
	} else {
		switch {
		case res.NotEncrypted:
			cur.Prepared = true
			cur.Password = ""
			cur.State = StateQueued
		case res.Hit != nil:
			cur.Prepared = true
			cur.Password = res.Hit.Password
			cur.PasswordTried = res.Tried
			cur.State = StateQueued
		case res.AllFailed:
			cur.State = StateWaitingPassword
			cur.PasswordTried = res.Tried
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
		cur.RetryAt = time.Time{}
	}
	if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
		slog.Warn("任务试库结束时写分片失败", "job", id, "err", persistErr)
	}
	m.wakeLocked()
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

// finishRunningLocked 释放运行槽；最后一个工作量（解压或试库）释放时
// 关闭 idleCh，供热更等待「只等 running」。
func (m *Manager) finishRunningLocked(id string) {
	delete(m.running, id)
	m.maybeIdleLocked()
}

func (m *Manager) finishProbingLocked(id string) {
	delete(m.probing, id)
	m.maybeIdleLocked()
}

// workCountLocked 是占用心跳的工作量：解压槽 + 试库。试库不占解压槽，
// 但热更时应等它结束，避免 exec 打断引擎子进程。
func (m *Manager) workCountLocked() int {
	return len(m.running) + len(m.probing)
}

func (m *Manager) maybeIdleLocked() {
	if m.workCountLocked() == 0 {
		close(m.idleCh)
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
	req := extract.Request{
		JobID:        j.ID,
		UID:          j.OwnerUID,
		DestDir:      j.BaseDir,
		Password:     j.Password,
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
		OnProgress: func(p engine.Progress) {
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
		},
	}
	if j.Group != nil {
		req.Source = j.Group.First
		req.Group = j.Group
	} else if len(j.Source) > 0 {
		req.Source = j.Source[0]
	}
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
		cur.State = StateWaitingPassword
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
