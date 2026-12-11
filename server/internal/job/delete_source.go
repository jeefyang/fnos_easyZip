package job

import (
	"context"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/extract"
)

const sourceDeleteWarningPrefix = "SOURCE_DELETE_"

// RetryDeleteSource 在删源失败后按入队快照重删（SPEC §6.9 / §14.5）。
// 只对本人已完成的解压任务生效；快照只在内存里，进程重启后无法安全核对，
// 因此此时返回冲突让用户重新解压，而不是按新 stat 盲删。
func (m *Manager) RetryDeleteSource(ctx context.Context, uid int, id string, isAdmin bool) (*Job, error) {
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
	if j.Kind != KindExtract || j.State != StateDone {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "只有已完成的解压任务可以重试删除", "刷新任务列表后重试")
	}
	var group extract.Group
	if j.Group != nil {
		group = *j.Group
	}
	if len(group.Snapshots) == 0 {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "源文件快照已失效，无法安全删除", "重新解压该压缩包后再删除源")
	}
	if m.deleting[id] {
		m.mu.Unlock()
		return nil, apperr.New(apperr.CodeJobStateConflict, "正在重试删除", "稍后刷新任务列表")
	}
	m.deleting[id] = true
	owner := j.OwnerUID
	m.mu.Unlock()

	deleted, warnings, delErr := m.svc.DeleteSource(ctx, owner, group)

	m.mu.Lock()
	defer m.mu.Unlock()
	delete(m.deleting, id)
	j = m.jobs[id]
	if j == nil {
		return nil, jobNotFound()
	}
	seen := make(map[string]bool, len(j.Deleted)+len(deleted))
	for _, p := range j.Deleted {
		seen[p] = true
	}
	for _, p := range deleted {
		if !seen[p] {
			j.Deleted = append(j.Deleted, p)
			seen[p] = true
		}
	}
	// 重试结果替换旧的删源告警；其他告警（如包内只有目录）保留。
	kept := make([]Warning, 0, len(j.Warnings)+len(warnings))
	for _, w := range j.Warnings {
		if !strings.HasPrefix(w.Code, sourceDeleteWarningPrefix) {
			kept = append(kept, w)
		}
	}
	for _, w := range warnings {
		kept = append(kept, Warning{Code: w.Code, Message: w.Message, Path: w.Path})
	}
	j.Warnings = kept
	if err := m.persistLocked(owner); err != nil {
		return cloneJob(j), err
	}
	if delErr != nil {
		return cloneJob(j), delErr
	}
	return cloneJob(j), nil
}
