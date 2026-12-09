package job

import (
	"context"
	"errors"
	"log/slog"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/extract"
)

// maxTerminalHistory 是每用户保留的终态任务上限（SPEC §8.2）。
const maxTerminalHistory = 10000

// recoverLocked 合并所有用户分片并按 phase 收敛中断任务。
// 单个分片读取失败只记录并继续，避免一个损坏文件拖垮整个服务启动。
func (m *Manager) recoverLocked() error {
	if m.st == nil {
		return nil
	}
	var firstErr error
	for _, uid := range m.allUserIDsLocked() {
		if err := m.ensureLoadedLocked(uid); err != nil {
			slog.Warn("读取任务分片失败，跳过恢复", "uid", uid, "err", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		allowed, denied, err := m.authorizeRecoveryLocked(uid)
		if err != nil {
			slog.Warn("恢复授权检查失败，跳过该用户", "uid", uid, "err", err)
			if firstErr == nil {
				firstErr = err
			}
			continue
		}
		changed := m.recoverUserLocked(uid, allowed, denied)
		if m.pruneHistoryLocked(uid) > 0 {
			changed = true
		}
		if changed {
			if err := m.persistLocked(uid); err != nil {
				slog.Warn("恢复后写任务分片失败", "uid", uid, "err", err)
				if firstErr == nil {
					firstErr = err
				}
			}
		}
	}
	return firstErr
}

// authorizeRecoveryLocked 在碰任何磁盘路径前，按 CLAUDE.md 的文件访问判定链
// 复核目标目录：paths.Guard 解析真实路径与授权根边界，再查平台 writable。
// 未通过的任务不碰磁盘，由 recoverUserLocked 仅改元数据判失败/取消；
// 绝不 fail-open。
func (m *Manager) authorizeRecoveryLocked(uid int) (map[string]bool, map[string]error, error) {
	allowed := make(map[string]bool)
	denied := make(map[string]error)
	var bases []string
	seen := make(map[string]bool)
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j == nil || j.BaseDir == "" || !needsRecoveryFileAccess(j) {
			continue
		}
		if !seen[j.BaseDir] {
			seen[j.BaseDir] = true
			bases = append(bases, j.BaseDir)
		}
	}
	if len(bases) == 0 {
		return allowed, denied, nil
	}
	if m.access == nil {
		return nil, nil, apperr.New(apperr.CodeInternal, "授权服务未配置", "反馈诊断信息")
	}
	ctx := m.ctx
	if ctx == nil {
		ctx = context.Background()
	}
	results, err := m.access.CheckPaths(ctx, uid, authz.OpWrite, bases...)
	if err != nil {
		return nil, nil, err
	}
	if len(results) != len(bases) {
		return nil, nil, apperr.New(apperr.CodeInternal, "恢复授权结果不完整", "反馈诊断信息")
	}
	realBase := make(map[string]string, len(bases))
	baseErr := make(map[string]error, len(bases))
	for i, base := range bases {
		if results[i].Err != nil {
			baseErr[base] = results[i].Err
			continue
		}
		if results[i].Path == "" {
			baseErr[base] = apperr.New(apperr.CodeInternal, "恢复目标目录解析异常", "反馈诊断信息")
			continue
		}
		realBase[base] = results[i].Path
	}
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j == nil || j.BaseDir == "" || !needsRecoveryFileAccess(j) {
			continue
		}
		if reason, bad := baseErr[j.BaseDir]; bad {
			denied[id] = reason
			continue
		}
		real, ok := realBase[j.BaseDir]
		if !ok {
			denied[id] = apperr.New(apperr.CodeInternal, "恢复目标目录未通过校验", "反馈诊断信息")
			continue
		}
		j.BaseDir = real
		allowed[id] = true
	}
	return allowed, denied, nil
}

// needsRecoveryFileAccess 报告收敛该任务是否会触碰磁盘。landed/deleting 只补
// 记完成态，queued/waiting_password 只改内存与元数据，都不需要再授权。
func needsRecoveryFileAccess(j *Job) bool {
	switch j.State {
	case StateCancelling:
		return true
	case StateRunning:
		phase := ""
		if j.Phase != nil {
			phase = *j.Phase
		}
		switch phase {
		case string(extract.PhaseLanded), string(extract.PhaseDeleting):
			return false
		default:
			return true
		}
	}
	return false
}

// recoverUserLocked 按 SPEC §8.2 的矩阵收敛一个用户的任务，返回是否有改动。
// allowed 是已通过授权、可以触碰磁盘的任务；denied 记录未通过授权的任务及原因，
// 这些任务只改元数据判失败/取消，不碰磁盘。
func (m *Manager) recoverUserLocked(uid int, allowed map[string]bool, denied map[string]error) bool {
	now := m.now().UTC()
	changed := false
	for _, id := range append([]string(nil), m.userJobs[uid]...) {
		j := m.jobs[id]
		if j == nil {
			continue
		}
		if j.BaseDir != "" && needsRecoveryFileAccess(j) && !allowed[id] {
			m.failRecoveryAccessLocked(j, now, denied[id])
			changed = true
			continue
		}
		switch j.State {
		case StateRunning:
			changed = m.convergeRunningLocked(j, now) || changed
		case StateCancelling:
			removeJobTemp(j)
			removePartFile(j)
			j.State = StateCancelled
			j.EndedAt = &now
			j.Phase = nil
			j.Progress = nil
			j.CurrentFile = nil
			j.Error = nil
			changed = true
		case StateWaitingPassword:
			// 密码不落盘；重启后试过集合清零，重新要密码。
			if j.PasswordTried != 0 || j.PasswordConflict || j.Phase != nil || j.Progress != nil || j.CurrentFile != nil || j.Password != "" {
				j.Password = ""
				j.PasswordTried = 0
				j.Prepared = false
				j.ValidatePassword = false
				j.PasswordConflict = false
				j.Phase = nil
				j.Progress = nil
				j.CurrentFile = nil
				changed = true
			}
		case StateQueued:
			if j.Kind == KindCompress && j.PasswordSet {
				// 密码不落盘；重启后无法恢复加密压缩，判失败让用户重新提交。
				j.State = StateFailed
				j.EndedAt = &now
				j.PartPath = ""
				j.Error = &Error{
					Code:    string(apperr.CodePasswordRequired),
					Message: "应用重启后无法恢复加密压缩",
					Hint:    "重新提交压缩任务并输入密码",
				}
				changed = true
				continue
			}
			if j.Phase != nil || j.Progress != nil || j.CurrentFile != nil {
				j.Phase = nil
				j.Progress = nil
				j.CurrentFile = nil
				changed = true
			}
		}
	}
	return changed
}

// convergeRunningLocked 只认磁盘上的 phase，不猜进程状态。
func (m *Manager) convergeRunningLocked(j *Job, now time.Time) bool {
	if j.Kind == KindCompress {
		// 压缩没有 phase；进程已中断，清本次半成品并判失败（SPEC §8.2）。
		removePartFile(j)
		m.markInterruptedLocked(j, now)
		return true
	}
	phase := ""
	if j.Phase != nil {
		phase = *j.Phase
	}
	switch phase {
	case string(extract.PhaseExtracted):
		return m.resumeLandingLocked(j, now)
	case string(extract.PhaseLanding):
		// 最终路径已存在且确实是本次 rename 的产物，才补记 landed。
		if landingMatches(j) {
			removeJobTemp(j)
			j.Phase = phaseString(extract.PhaseLanded)
			m.markRecoveredDoneLocked(j, now, j.DeleteSource)
			return true
		}
		return m.resumeLandingLocked(j, now)
	case string(extract.PhaseLanded):
		m.markRecoveredDoneLocked(j, now, j.DeleteSource)
		return true
	case string(extract.PhaseDeleting):
		// 已删清单由 OnDeleted 逐条落盘；不自动续删。
		m.markRecoveredDoneLocked(j, now, true)
		return true
	default:
		// extracting、空 phase 或未知 phase：进程已中断。
		m.markInterruptedLocked(j, now)
		return true
	}
}

// resumeLandingLocked 对 extracted/landing 阶段重做落位，不重新解压。
// 落位前补跑一次 R5：引擎退出 0 与改名之间崩溃时，临时目录里还可能是
// 原始字节的名字；该操作只动非法 UTF-8 名，重复执行是幂等的。
func (m *Manager) resumeLandingLocked(j *Job, now time.Time) bool {
	if j.BaseDir == "" {
		m.markInterruptedLocked(j, now)
		return true
	}
	if temp, err := extract.TempDir(j.BaseDir, j.ID); err == nil {
		if _, statErr := os.Stat(temp); statErr == nil {
			if _, fixErr := extract.FixEncodingDir(temp, firstVolume(j), j.Encoding); fixErr != nil {
				slog.Warn("恢复落位前编码修复失败", "job", j.ID, "err", fixErr)
			}
		}
	}
	// 与正常解压一致：rename 前先把 phase 落成 landing。这样恢复过程中
	// 再崩溃时，下次启动会走 landing 分支按最终路径判断，而不是把已落位
	// 的结果误判为 INTERRUPTED。
	j.Phase = phaseString(extract.PhaseLanding)
	if persistErr := m.persistLocked(j.OwnerUID); persistErr != nil {
		slog.Warn("恢复落位前写阶段失败", "job", j.ID, "err", persistErr)
	}
	target, warnings, err := extract.RecoverLanding(j.BaseDir, j.ID, j.Name, j.SmartExtract, func(t string, dev, ino uint64, hasID bool) {
		v := t
		j.Dest = &v
		j.LandingDev = dev
		j.LandingIno = ino
		j.LandingHasID = hasID
		j.LastProgressAt = m.now()
		if persistErr := m.persistLocked(j.OwnerUID); persistErr != nil {
			slog.Warn("恢复落位前写分片失败", "job", j.ID, "err", persistErr)
		}
	})
	if err == nil {
		v := target
		j.Dest = &v
		j.Phase = phaseString(extract.PhaseLanded)
		j.Warnings = warningsOf(warnings)
		// 单根落位后 land 会清理临时目录；再兜底一次，失败只记日志。
		removeJobTemp(j)
		m.markRecoveredDoneLocked(j, now, j.DeleteSource)
		return true
	}
	var ae *apperr.Error
	if errors.Is(err, extract.ErrNoTemp) || errors.Is(err, extract.ErrEmptyTemp) ||
		(errors.As(err, &ae) && ae.Code == apperr.CodeInvalidRequest) {
		m.markInterruptedLocked(j, now)
		return true
	}
	// 落位本身失败（如目标不可写）：按普通失败处理，清本 job 临时目录。
	removeJobTemp(j)
	j.State = StateFailed
	j.EndedAt = &now
	j.Dest = nil
	j.LandingDev = 0
	j.LandingIno = 0
	j.LandingHasID = false
	j.Error = jobError(err)
	j.Progress = nil
	j.CurrentFile = nil
	return true
}

func (m *Manager) failRecoveryAccessLocked(j *Job, now time.Time, reason error) {
	if j.State == StateCancelling {
		j.State = StateCancelled
		j.EndedAt = &now
		j.Phase = nil
		j.Progress = nil
		j.CurrentFile = nil
		j.Error = nil
		slog.Warn("恢复时无法访问目标目录，任务判取消且未清理临时目录",
			"job", j.ID, "base", j.BaseDir, "err", reason)
		return
	}
	code := apperr.CodeACLDenied
	message := "重启恢复时无法访问目标目录"
	var ae *apperr.Error
	if errors.As(reason, &ae) {
		code = ae.Code
		if code == apperr.CodePathNotFound {
			message = "重启恢复时目标目录已不存在"
		}
	}
	j.State = StateFailed
	j.EndedAt = &now
	j.Dest = nil
	j.LandingDev = 0
	j.LandingIno = 0
	j.LandingHasID = false
	j.Error = &Error{
		Code:    string(code),
		Message: message,
		Hint:    "恢复目录权限后重试任务",
	}
	j.Progress = nil
	j.CurrentFile = nil
	slog.Warn("恢复时无法访问目标目录，任务判失败且未清理临时目录",
		"job", j.ID, "base", j.BaseDir, "err", reason)
}

func (m *Manager) markInterruptedLocked(j *Job, now time.Time) {
	removeJobTemp(j)
	j.State = StateFailed
	j.EndedAt = &now
	// 压缩的输出路径入队即确定，中断后仍应展示；解压的落点未产生则清空。
	if j.Kind != KindCompress {
		j.Dest = nil
	}
	j.LandingDev = 0
	j.LandingIno = 0
	j.LandingHasID = false
	j.Error = &Error{
		Code:    string(apperr.CodeInterrupted),
		Message: "任务因应用重启而中断",
		Hint:    "重试任务",
	}
	j.Progress = nil
	j.CurrentFile = nil
}

func (m *Manager) markRecoveredDoneLocked(j *Job, now time.Time, deleteInterrupted bool) {
	j.State = StateDone
	j.EndedAt = &now
	j.Error = nil
	j.Progress = nil
	j.CurrentFile = nil
	if deleteInterrupted {
		addWarningOnce(j, extract.WarningSourceDeleteInterrupted, "应用重启，删源未完成")
	}
}

func addWarningOnce(j *Job, code, message string) {
	for _, w := range j.Warnings {
		if w.Code == code {
			return
		}
	}
	j.Warnings = append(j.Warnings, Warning{Code: code, Message: message})
}

// landingMatches 只在最终路径位于目标目录内、非空、且（平台支持时）
// dev+ino 与落位前记录的源身份一致时，才认定 rename 已完成。
func landingMatches(j *Job) bool {
	if j.Dest == nil || !underBase(j.BaseDir, *j.Dest) || !extract.HasContent(*j.Dest) {
		return false
	}
	if !j.LandingHasID {
		return true
	}
	return extract.MatchesIdentity(*j.Dest, j.LandingDev, j.LandingIno)
}

func underBase(base, target string) bool {
	if base == "" || target == "" {
		return false
	}
	rel, err := filepath.Rel(base, target)
	if err != nil {
		return false
	}
	return rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))
}

// removeJobTemp 只删任务元数据里登记为该 job 的临时目录。
func removeJobTemp(j *Job) {
	if j.BaseDir == "" {
		return
	}
	if err := extract.RemoveTemp(j.BaseDir, j.ID); err != nil {
		slog.Warn("清理任务临时目录失败", "job", j.ID, "base", j.BaseDir, "err", err)
	}
}

// removePartFile 只删任务元数据里登记为本次压缩的 .easyzip-part。
func removePartFile(j *Job) {
	if j.PartPath == "" {
		return
	}
	if err := os.Remove(j.PartPath); err != nil && !os.IsNotExist(err) {
		slog.Warn("清理压缩半成品失败", "job", j.ID, "part", j.PartPath, "err", err)
	}
	j.PartPath = ""
}

// pruneHistoryLocked 只淘汰最旧的终态任务，绝不淘汰活动任务。
func (m *Manager) pruneHistoryLocked(uid int) int {
	limit := m.maxHistory
	if limit <= 0 {
		return 0
	}
	terminal := make([]*Job, 0)
	for _, id := range m.userJobs[uid] {
		if j := m.jobs[id]; j != nil && j.State.Terminal() {
			terminal = append(terminal, j)
		}
	}
	if len(terminal) <= limit {
		return 0
	}
	sort.Slice(terminal, func(i, k int) bool {
		a, b := terminal[i], terminal[k]
		if a.EndedAt != nil && b.EndedAt != nil && !a.EndedAt.Equal(*b.EndedAt) {
			return a.EndedAt.Before(*b.EndedAt)
		}
		if (a.EndedAt == nil) != (b.EndedAt == nil) {
			return a.EndedAt == nil
		}
		if !a.CreatedAt.Equal(b.CreatedAt) {
			return a.CreatedAt.Before(b.CreatedAt)
		}
		return a.ID < b.ID
	})
	drop := make(map[string]bool, len(terminal)-limit)
	for _, j := range terminal[:len(terminal)-limit] {
		drop[j.ID] = true
		delete(m.jobs, j.ID)
	}
	kept := m.userJobs[uid][:0]
	for _, id := range m.userJobs[uid] {
		if !drop[id] {
			kept = append(kept, id)
		}
	}
	m.userJobs[uid] = kept
	return len(drop)
}
