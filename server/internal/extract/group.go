package extract

import (
	"context"
	"os"
	"path/filepath"
	"time"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/paths"
)

// Group 是 R0 归组后的卷组快照。
type Group struct {
	First         string
	Members       []string // 按卷序排列的现有成员
	Missing       []string // 中间缺口的完整路径
	Total         int      // 期望卷数（含缺口；无法推断时等于现有卷数）
	PackageName   string   // 包名主干，用于落位目录名
	IsVolume      bool
	Snapshots     []Snapshot
	DeleteAllowed bool // 所有成员是否都具备 deletable
}

// Snapshot 是删源前核对成员身份的快照，对应 SPEC §6.9 的 dev + ino + size + mtime。
type Snapshot struct {
	Path    string
	Size    int64
	ModTime time.Time
	Dev     uint64
	Ino     uint64
	HasID   bool
}

// Analyze 执行 R0/R1 的入队校验：文件存在、大小非零、首卷在场、ACL 可读。
// 缺中间卷不阻止解析，缺失编号记录在 Group.Missing 中，失败时用于点名。
func (s *Service) Analyze(ctx context.Context, uid int, source string) (Group, error) {
	if s == nil || s.Access == nil {
		return Group{}, apperr.New(apperr.CodeAuthRequired, "缺少身份信息", "请从飞牛桌面打开本应用")
	}
	real, err := s.Access.Check(ctx, uid, authz.OpRead, source)
	if err != nil {
		return Group{}, err
	}
	if len(real) != 1 {
		return Group{}, apperr.New(apperr.CodeInternal, "源文件解析异常", "反馈诊断信息")
	}
	selected := real[0]
	st, err := os.Lstat(selected)
	if err != nil {
		if os.IsNotExist(err) {
			return Group{}, apperr.NotFound()
		}
		return Group{}, apperr.Wrap(err, "读取源文件失败")
	}
	if !st.Mode().IsRegular() {
		return Group{}, apperr.New(apperr.CodeInvalidRequest, "只能解压文件，不能选择目录", "选择一个压缩包文件")
	}
	if st.Size() == 0 {
		return Group{}, zeroSize(selected)
	}

	info := paths.ResolveVolumeGroup(selected)
	dir := filepath.Dir(selected)
	g := Group{
		IsVolume: info.IsVolume,
		Total:    info.Total,
	}
	if info.IsVolume {
		if info.First == "" {
			return Group{}, missingFirst(selected)
		}
		first := filepath.Join(dir, info.First)
		if _, err := os.Lstat(first); err != nil {
			if os.IsNotExist(err) {
				return Group{}, missingFirst(first)
			}
			return Group{}, apperr.Wrap(err, "读取首卷失败")
		}
		g.First = first
		for _, name := range info.Members {
			g.Members = append(g.Members, filepath.Join(dir, name))
		}
		for _, name := range info.Missing {
			g.Missing = append(g.Missing, filepath.Join(dir, name))
		}
	} else {
		g.First = selected
		g.Members = []string{selected}
		g.Total = 1
	}
	if len(g.Members) == 0 {
		g.Members = []string{g.First}
	}
	if !containsPath(g.Members, g.First) {
		g.Members = append([]string{g.First}, g.Members...)
	}
	if g.Total < len(g.Members) {
		g.Total = len(g.Members)
	}

	// 首卷与全部成员都要可读；任何一卷失败都拒绝，不 fail-open。
	// 先做授权解析，再读成员元数据，避免跟随越界符号链接。
	if _, err := s.Access.Check(ctx, uid, authz.OpRead, g.Members...); err != nil {
		return Group{}, err
	}

	for _, member := range g.Members {
		fi, err := os.Lstat(member)
		if err != nil {
			if os.IsNotExist(err) {
				return Group{}, apperr.NotFound()
			}
			return Group{}, apperr.Wrap(err, "读取分卷失败")
		}
		if !fi.Mode().IsRegular() {
			return Group{}, apperr.New(apperr.CodeInvalidRequest, "分卷不是普通文件", "重新选择压缩包")
		}
		if fi.Size() == 0 {
			return Group{}, zeroSize(member)
		}
		g.Snapshots = append(g.Snapshots, snapshotOf(member, fi))
	}

	if _, err := s.Access.Check(ctx, uid, authz.OpDelete, g.Members...); err == nil {
		g.DeleteAllowed = true
	}

	g.PackageName = safeName(paths.PackageStem(filepath.Base(g.First)))
	return g, nil
}

func snapshotOf(path string, fi os.FileInfo) Snapshot {
	dev, ino, ok := fileIdentity(path, fi)
	return Snapshot{
		Path:    path,
		Size:    fi.Size(),
		ModTime: fi.ModTime(),
		Dev:     dev,
		Ino:     ino,
		HasID:   ok,
	}
}

func containsPath(list []string, target string) bool {
	for _, item := range list {
		if item == target {
			return true
		}
	}
	return false
}

func missingFirst(first string) *apperr.Error {
	return apperr.New(apperr.CodeMissingVolume,
		"缺少首卷 "+filepath.Base(first)+"，无法解压",
		"补齐该卷后重试")
}

func zeroSize(path string) *apperr.Error {
	return apperr.New(apperr.CodeInvalidRequest,
		"文件大小为 0，无法解压："+filepath.Base(path),
		"换一个完整文件")
}
