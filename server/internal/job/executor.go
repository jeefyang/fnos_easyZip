package job

import (
	"context"
	"errors"
	"log/slog"
	"sort"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/engine"
	"easyzip/internal/extract"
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
	}
}

// dispatch 在有空槽时按用户轮转取 queued 任务。一个任务从解压到落位、删源
// 全程占一个槽（SPEC §8.1）。
func (m *Manager) dispatch() {
	for {
		m.mu.Lock()
		if m.stopping || m.ctx == nil || len(m.running) >= m.concurrency {
			m.mu.Unlock()
			return
		}
		j := m.pickNextLocked()
		if j == nil {
			m.mu.Unlock()
			return
		}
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
		ctx, cancel := context.WithCancel(m.ctx)
		m.running[j.ID] = cancel
		if err := m.persistLocked(j.OwnerUID); err != nil {
			slog.Warn("任务启动时写分片失败", "job", j.ID, "err", err)
		}
		m.wg.Add(1)
		m.mu.Unlock()

		go m.run(ctx, j.ID)
	}
}

func (m *Manager) pickNextLocked() *Job {
	users := make([]int, 0)
	for uid, ids := range m.userJobs {
		for _, id := range ids {
			if j := m.jobs[id]; j != nil && j.State == StateQueued && m.readyLocked(j) {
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
		if j == nil || j.State != StateQueued || !m.readyLocked(j) {
			continue
		}
		if best == nil || j.Order < best.Order || (j.Order == best.Order && j.ID < best.ID) {
			best = j
		}
	}
	return best
}

func (m *Manager) readyLocked(j *Job) bool {
	return j.RetryAt.IsZero() || !m.now().Before(j.RetryAt)
}

func (m *Manager) run(ctx context.Context, id string) {
	defer m.wg.Done()

	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		delete(m.running, id)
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
				if err := m.persistLocked(cur.OwnerUID); err != nil {
					slog.Warn("写任务阶段失败", "job", id, "err", err)
				}
			}
			m.mu.Unlock()
		},
		OnProgress: func(p engine.Progress) {
			m.mu.Lock()
			if cur := m.jobs[id]; cur != nil {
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
		delete(m.running, id)
		if cur != nil && !m.stopping {
			now := m.now().UTC()
			cur.State = StateFailed
			cur.EndedAt = &now
			cur.Error = &Error{Code: string(apperr.CodeInternal), Message: "任务缺少源文件信息", Hint: "重新提交任务"}
			_ = m.persistLocked(cur.OwnerUID)
			m.wakeLocked()
		}
		m.mu.Unlock()
		return
	}

	res, err := m.svc.Extract(ctx, req)

	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.running, id)
	cur := m.jobs[id]
	if cur == nil {
		return
	}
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
		if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
			slog.Warn("任务取消时写分片失败", "job", id, "err", persistErr)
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
		// 补密码端点由 T5 提供；本票只负责进入 waiting_password 并释放槽位。
		cur.State = StateWaitingPassword
		cur.PasswordTried++
		cur.Progress = nil
		cur.CurrentFile = nil
	default:
		if cur.Attempts < 2 && isTransient(err) {
			// 临时 IO / 文件占用类错误：延迟 2 秒从零重来一次（SPEC §8.2）。
			cur.State = StateQueued
			cur.RetryAt = now.Add(m.retryDelay)
			cur.Progress = nil
			cur.CurrentFile = nil
			cur.Error = nil
		} else {
			cur.State = StateFailed
			cur.EndedAt = &now
			cur.Progress = nil
			cur.CurrentFile = nil
			cur.Error = jobError(err)
		}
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
