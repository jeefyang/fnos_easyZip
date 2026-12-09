package extract

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"path/filepath"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
)

// DeleteSource 按入队快照执行或重试删源，供 Extract 与任务层的「重试删除」复用。
// 无删除权限或快照不完整时返回告警而不是错误；任务本身仍是完成态。
func (s *Service) DeleteSource(ctx context.Context, uid int, group Group) ([]string, []Warning, error) {
	return s.deleteSource(ctx, uid, group, nil)
}

func (s *Service) deleteSource(ctx context.Context, uid int, group Group, onDeleted func(string)) ([]string, []Warning, error) {
	if s == nil || s.Access == nil {
		return nil, nil, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	if len(group.Snapshots) == 0 {
		return nil, []Warning{{
			Code:    WarningSourceDeleteIncomplete,
			Message: "源文件快照不完整，未删除源",
		}}, nil
	}
	for _, snap := range group.Snapshots {
		if !containsPath(group.Members, snap.Path) {
			return nil, []Warning{{
				Code:    WarningSourceDeleteIncomplete,
				Message: "源文件快照与卷组不一致，未删除源",
			}}, nil
		}
	}
	// 已不存在的成员按 ENOENT 视为已达成，不参与 ACL 检查；
	// 否则「重试删除」会在第一次部分成功后被误报为无权限。
	existing := make([]string, 0, len(group.Members))
	for _, member := range group.Members {
		if _, err := os.Lstat(member); err == nil || !errors.Is(err, os.ErrNotExist) {
			existing = append(existing, member)
		}
	}
	if len(existing) > 0 {
		if _, err := s.Access.Check(ctx, uid, authz.OpDelete, existing...); err != nil {
			return nil, []Warning{{
				Code:    WarningSourceDeleteDenied,
				Message: "本次不会删除源（无删除权限）",
			}}, nil
		}
	}
	deleted, warnings, err := deleteSources(ctx, group.Snapshots, onDeleted)
	if err != nil {
		return deleted, warnings, err
	}
	if len(group.Snapshots) != len(group.Members) {
		warnings = append(warnings, Warning{
			Code:    WarningSourceDeleteIncomplete,
			Message: "源文件快照不完整，仅按已记录的文件删除",
		})
	}
	return deleted, warnings, nil
}

// deleteSources 按入队快照逐个核对 dev+ino+size+mtime 后删除。
// ENOENT 视为已达成；身份对不上只跳过该文件并告警；删除失败不把任务判失败。
// ctx 取消时立即停止，已删清单通过 onDeleted 逐条交给调用方落盘。
func deleteSources(ctx context.Context, snapshots []Snapshot, onDeleted func(string)) ([]string, []Warning, error) {
	var deleted []string
	var warnings []Warning
	var failed []string
	gone := 0

	for _, snap := range snapshots {
		if err := ctx.Err(); err != nil {
			return deleted, warnings, err
		}
		fi, err := os.Lstat(snap.Path)
		if err != nil {
			if errors.Is(err, os.ErrNotExist) {
				gone++
				continue
			}
			failed = append(failed, fmt.Sprintf("%s：%v", filepath.Base(snap.Path), err))
			continue
		}
		if !sameSnapshot(snap, fi) {
			name := filepath.Base(snap.Path)
			slog.Warn("源文件身份与入队快照不一致，跳过删除", "path", snap.Path)
			warnings = append(warnings, Warning{
				Code:    WarningSourceDeleteSkipped,
				Message: "源文件已被替换或改动，已跳过：" + name,
				Path:    snap.Path,
			})
			continue
		}
		if err := os.Remove(snap.Path); err != nil {
			if errors.Is(err, os.ErrNotExist) {
				gone++
				continue
			}
			failed = append(failed, fmt.Sprintf("%s：%v", filepath.Base(snap.Path), err))
			continue
		}
		deleted = append(deleted, snap.Path)
		if onDeleted != nil {
			onDeleted(snap.Path)
		}
	}

	if len(failed) > 0 {
		message := fmt.Sprintf("已删除 %d/%d 个文件，%d 个失败",
			len(deleted), len(snapshots), len(failed))
		if gone > 0 {
			message += fmt.Sprintf("，%d 个已不存在", gone)
		}
		message += "：" + strings.Join(failed, "；")
		warnings = append(warnings, Warning{
			Code:    WarningSourceDeletePartial,
			Message: message,
		})
	}
	return deleted, warnings, nil
}

func sameSnapshot(snap Snapshot, fi os.FileInfo) bool {
	if fi.Size() != snap.Size || !fi.ModTime().Equal(snap.ModTime) {
		return false
	}
	if !snap.HasID {
		return false
	}
	dev, ino, ok := fileIdentity(snap.Path, fi)
	if !ok {
		return false
	}
	return dev == snap.Dev && ino == snap.Ino
}
