package job

import (
	"context"
	"log/slog"

	"easyzip/internal/apperr"
)

// runCompress 执行一个压缩作业。压缩与解压共用并发槽；阶段恒为 null，
// 半成品由 compress.Service 负责清理，任务层只把它落盘供恢复使用。
func (m *Manager) runCompress(ctx context.Context, id string) {
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil {
		m.finishRunningLocked(id)
		m.mu.Unlock()
		return
	}
	if m.comp == nil {
		// 配置缺失不应让任务永远停在 running；按内部错误收敛。
		now := m.now().UTC()
		j.State = StateFailed
		j.EndedAt = &now
		j.Progress = nil
		j.CurrentFile = nil
		j.Error = &Error{Code: string(apperr.CodeInternal), Message: "压缩服务未配置", Hint: "反馈诊断信息"}
		m.finishRunningLocked(id)
		m.pruneHistoryLocked(j.OwnerUID)
		_ = m.persistLocked(j.OwnerUID)
		m.mu.Unlock()
		m.wakeLocked()
		return
	}
	req := m.compressRequest(j)
	owner := j.OwnerUID
	usedPassword := req.Password
	comp := m.comp
	m.mu.Unlock()

	req.OnProgress = m.progressCallback(id)
	req.OnPrepare = func(part string) {
		m.mu.Lock()
		if cur := m.jobs[id]; cur != nil {
			cur.PartPath = part
			cur.LastProgressAt = m.now()
			if err := m.persistLocked(cur.OwnerUID); err != nil {
				slog.Warn("记录压缩半成品失败", "job", id, "err", err)
			}
		}
		m.mu.Unlock()
	}

	res, err := comp.Compress(ctx, req)
	if err == nil && usedPassword != "" {
		m.recordPasswordUse(owner, usedPassword)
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
	// 进程正在退出：交给启动恢复收敛（§8.2）。
	if m.stopping {
		return
	}
	now := m.now().UTC()
	cur.PartPath = ""
	cur.Phase = nil
	cur.Progress = nil
	cur.CurrentFile = nil

	if cur.State == StateCancelling {
		cur.State = StateCancelled
		cur.EndedAt = &now
		cur.Error = nil
		m.pruneHistoryLocked(cur.OwnerUID)
		if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
			slog.Warn("压缩取消时写分片失败", "job", id, "err", persistErr)
		}
		m.wakeLocked()
		return
	}
	switch {
	case stalled:
		cur.State = StateFailed
		cur.EndedAt = &now
		cur.Error = &Error{
			Code:    string(apperr.CodeStalled),
			Message: "任务长时间无进展，已终止",
			Hint:    "重试任务",
		}
	case err == nil:
		cur.State = StateDone
		cur.EndedAt = &now
		v := res.Dest
		cur.Dest = &v
	case isCancelled(ctx, err):
		cur.State = StateCancelled
		cur.EndedAt = &now
		cur.Error = nil
	default:
		cur.State = StateFailed
		cur.EndedAt = &now
		cur.Error = jobError(err)
	}
	if cur.State.Terminal() {
		m.pruneHistoryLocked(cur.OwnerUID)
	}
	if persistErr := m.persistLocked(cur.OwnerUID); persistErr != nil {
		slog.Warn("压缩结束时写分片失败", "job", id, "err", persistErr)
	}
	m.wakeLocked()
}
