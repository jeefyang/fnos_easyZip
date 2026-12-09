package job

import (
	"context"
	"log/slog"

	"easyzip/internal/apperr"
	"easyzip/internal/engine"
)

// runCompress 执行一个压缩作业。压缩与解压共用并发槽；阶段恒为 null，
// 半成品由 compress.Service 负责清理，任务层只把它落盘供恢复使用。
func (m *Manager) runCompress(ctx context.Context, id string) {
	m.mu.Lock()
	j := m.jobs[id]
	if j == nil || m.comp == nil {
		m.finishRunningLocked(id)
		m.mu.Unlock()
		return
	}
	req := m.compressRequest(j)
	comp := m.comp
	m.mu.Unlock()

	req.OnProgress = func(p engine.Progress) {
		m.mu.Lock()
		if cur := m.jobs[id]; cur != nil {
			cur.LastProgressAt = m.now()
			// Percent < 0 表示引擎只有文字；不伪造进度（SPEC §8.1）。
			if p.Percent < 0 {
				cur.Progress = nil
			} else {
				cur.Progress = &Progress{Percent: p.Percent}
			}
		}
		m.mu.Unlock()
	}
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
