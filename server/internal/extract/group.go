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
	First         string     `json:"first"`
	Members       []string   `json:"members"`           // 按卷序排列的现有成员
	Missing       []string   `json:"missing,omitempty"` // 中间缺口的完整路径
	Total         int        `json:"total"`             // 期望卷数（含缺口；无法推断时等于现有卷数）
	PackageName   string     `json:"packageName"`       // 包名主干，用于落位目录名
	IsVolume      bool       `json:"isVolume"`
	Snapshots     []Snapshot `json:"snapshots,omitempty"`
	DeleteAllowed bool       `json:"deleteAllowed"` // 所有成员是否都具备 deletable
}

// Snapshot 是删源前核对成员身份的快照，对应 SPEC §6.9 的 dev + ino + size + mtime。
type Snapshot struct {
	Path    string    `json:"path"`
	Size    int64     `json:"size"`
	ModTime time.Time `json:"modTime"`
	Dev     uint64    `json:"dev"`
	Ino     uint64    `json:"ino"`
	HasID   bool      `json:"hasId"`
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
	g, err := ResolveGroup(real[0])
	if err != nil {
		return Group{}, err
	}
	// 首卷与全部成员都要可读；任何一卷失败都拒绝，不 fail-open。
	if _, err := s.Access.Check(ctx, uid, authz.OpRead, g.Members...); err != nil {
		return Group{}, err
	}
	if err := SnapshotGroup(&g); err != nil {
		return Group{}, err
	}
	if _, err := s.Access.Check(ctx, uid, authz.OpDelete, g.Members...); err == nil {
		g.DeleteAllowed = true
	}
	return g, nil
}

// ResolveGroup 执行 R0/R1 的文件系统归组与成员快照，不做 ACL。
// source 必须是调用方已经授权的真实路径；调用方仍须对返回的 Members 做读校验。
func ResolveGroup(source string) (Group, error) {
	st, err := os.Lstat(source)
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
		return Group{}, zeroSize(source)
	}

	info := paths.ResolveVolumeGroup(source)
	dir := filepath.Dir(source)
	g := Group{
		IsVolume: info.IsVolume,
		Total:    info.Total,
	}
	if info.IsVolume {
		if info.First == "" {
			return Group{}, missingFirst(source)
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
		g.First = source
		g.Members = []string{source}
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

	g.PackageName = safeName(paths.PackageStem(filepath.Base(g.First)))
	return g, nil
}

// SnapshotGroup 在成员已通过 ACL 后读取 dev/ino/size/mtime，并校验普通文件
// 与非零大小。ResolveGroup 不做这一步，避免在授权前读取成员元数据。
func SnapshotGroup(g *Group) error {
	if g == nil {
		return apperr.New(apperr.CodeInternal, "卷组为空", "反馈诊断信息")
	}
	g.Snapshots = g.Snapshots[:0]
	for _, member := range g.Members {
		fi, err := os.Lstat(member)
		if err != nil {
			if os.IsNotExist(err) {
				return apperr.NotFound()
			}
			return apperr.Wrap(err, "读取分卷失败")
		}
		if !fi.Mode().IsRegular() {
			return apperr.New(apperr.CodeInvalidRequest, "分卷不是普通文件", "重新选择压缩包")
		}
		if fi.Size() == 0 {
			return zeroSize(member)
		}
		g.Snapshots = append(g.Snapshots, snapshotOf(member, fi))
	}
	return nil
}

// SnapshotGroup 是 Service 上的薄包装，供任务层通过接口调用。
func (s *Service) SnapshotGroup(g *Group) error { return SnapshotGroup(g) }

// ResolveGroup 是 Service 上的薄包装，供任务层通过接口调用。
func (s *Service) ResolveGroup(source string) (Group, error) { return ResolveGroup(source) }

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
