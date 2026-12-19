// Package job 实现 SPEC §8 的任务模型与队列执行器。
//
// 本包只负责任务生命周期：R0 归组、排序、并发、状态迁移、取消与重试；
// 单包解压本身交给 internal/extract。任务按用户分片写入 users/<uid>/jobs.json。
package job

import (
	"crypto/rand"
	"fmt"
	"strconv"
	"time"

	"easyzip/internal/extract"
	"easyzip/internal/paths"
)

// State 是任务七态之一（SPEC §8.1）。
type State string

const (
	StateQueued          State = "queued"
	StateRunning         State = "running"
	StateWaitingPassword State = "waiting_password"
	StateCancelling      State = "cancelling"
	StateDone            State = "done"
	StateFailed          State = "failed"
	StateCancelled       State = "cancelled"
)

// Terminal 报告状态是否终态。
func (s State) Terminal() bool {
	return s == StateDone || s == StateFailed || s == StateCancelled
}

// Active 报告状态是否占用队列位置。
func (s State) Active() bool {
	return s == StateQueued || s == StateRunning ||
		s == StateWaitingPassword || s == StateCancelling
}

// Reorderable 报告状态是否允许拖拽重排。
func (s State) Reorderable() bool {
	return s == StateQueued || s == StateWaitingPassword
}

// Kind 是任务类型。
type Kind string

const (
	KindExtract  Kind = "extract"
	KindCompress Kind = "compress"
)

// Error 是 failed 任务的错误对象。
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Hint    string `json:"hint,omitempty"`
}

// Warning 是 done 任务的非致命问题。
type Warning struct {
	Code    string `json:"code"`
	Message string `json:"message"`
	Path    string `json:"path,omitempty"`
}

// Progress 是运行中任务的进度快照；不落盘。
type Progress struct {
	Percent    float64 `json:"percent"`
	BytesDone  int64   `json:"bytesDone"`
	BytesTotal int64   `json:"bytesTotal"`
	SpeedBps   float64 `json:"speedBps"`
	ETASec     int64   `json:"etaSec"`
}

// Volumes 是解压任务的卷组摘要。
type Volumes struct {
	IsVolume bool  `json:"isVolume"`
	First    int   `json:"first,omitempty"`
	Total    int   `json:"total"`
	Missing  []int `json:"missing"`
}

// Job 是对外契约里的任务对象（SPEC §9.2.1）。
//
// Group、BaseDir、Password 等执行期字段不序列化到接口；Password 也不落盘，
// 进程重启后需要用户重新提供（T9 的恢复流程会转 waiting_password）。
type Job struct {
	ID            string     `json:"id"`
	OwnerUID      int        `json:"ownerUid"`
	Kind          Kind       `json:"kind"`
	State         State      `json:"state"`
	Phase         *string    `json:"phase"`
	Name          string     `json:"name"`
	Source        []string   `json:"source"`
	Dest          *string    `json:"dest"`
	Order         int        `json:"order"`
	Progress      *Progress  `json:"progress"`
	CurrentFile   *string    `json:"currentFile"`
	Attempts      int        `json:"attempts"`
	Error         *Error     `json:"error"`
	Warnings      []Warning  `json:"warnings"`
	Volumes       *Volumes   `json:"volumes"`
	PasswordTried int        `json:"passwordTried"`
	Deleted       []string   `json:"deleted,omitempty"`
	CreatedAt     time.Time  `json:"createdAt"`
	StartedAt     *time.Time `json:"startedAt"`
	EndedAt       *time.Time `json:"endedAt"`

	Group        *extract.Group `json:"-"`
	BaseDir      string         `json:"-"`
	DestMode     string         `json:"-"`
	DestDir      string         `json:"-"`
	Encoding     string         `json:"-"`
	SmartExtract bool           `json:"-"`
	DeleteSource bool           `json:"-"`
	TryVault     bool           `json:"-"`
	// VaultCategories 限制自动试库只使用这些分类的条目；空表示全部分类。
	VaultCategories []string `json:"-"`
	Password        string   `json:"-"`
	// Prepared 表示本次尝试的密码已由试库解析完成（命中或确认未加密）。
	// 只在内存里有效；重启或用户补密码后重新解析。
	Prepared bool `json:"-"`
	// PasswordTouched 表示本次尝试的密码已在试库命中时记录过使用，
	// 任务成功结束时不再重复累加使用次数。
	PasswordTouched bool `json:"-"`
	// ValidatePassword 表示用户补的密码要先验证再占解压槽（SPEC §8.3）。
	ValidatePassword bool `json:"-"`
	// PasswordConflict 表示试库命中的密码在整套解压时仍报密码错，可能同时
	// 是数据损坏；仅 waiting_password 有意义（SPEC §6.4）。
	PasswordConflict bool      `json:"passwordConflict,omitempty"`
	RetryAt          time.Time `json:"-"`
	// 压缩作业的执行参数；不进入 Job 接口契约。
	CompressFormat string `json:"-"`
	CompressLevel  int    `json:"-"`
	SplitSize      string `json:"-"`
	CompressMethod string `json:"-"`
	CompressSolid  *bool  `json:"-"`
	CompressDict   string `json:"-"`
	TestAfter      bool   `json:"-"`
	// PasswordSet 记录入队时是否带了密码。密码本身不落盘；重启后无法恢复
	// 加密压缩，只能判失败让用户重新提交。
	PasswordSet bool `json:"-"`
	// PartPath 是本次压缩的半成品；取消与重启恢复按它清理（SPEC §15 C9）。
	PartPath string `json:"-"`
	// LastProgressAt 是运行中最近一次阶段、进度、落点或删源进展的时间，
	// 只用于 30 分钟停滞看门狗；不落盘（SPEC §8.1）。
	LastProgressAt time.Time `json:"-"`
	// TempSize/TempSampledAt 是临时目录字节数的上次采样，用于引擎没有
	// 进度回调时判断是否仍在写入；不落盘。
	TempSize      int64     `json:"-"`
	TempSampledAt time.Time `json:"-"`
	// LandingDev/LandingIno/LandingHasID 是落位 rename 前记录的源身份。
	// rename 不改 inode，恢复时用它确认目标路径确实是本次落位的结果，
	// 而不是恰好被别处创建的同名目录。
	LandingDev   uint64 `json:"-"`
	LandingIno   uint64 `json:"-"`
	LandingHasID bool   `json:"-"`
}

// Rejected 是批量入队时被拒的一项。
type Rejected struct {
	Path    string `json:"path"`
	Code    string `json:"code"`
	Message string `json:"message"`
}

// SubmitResult 是批量入队结果。
type SubmitResult struct {
	Jobs     []*Job     `json:"jobs"`
	Rejected []Rejected `json:"rejected"`
}

// ListResult 是任务列表的一页。
type ListResult struct {
	Jobs       []*Job `json:"jobs"`
	NextCursor string `json:"nextCursor,omitempty"`
}

var crockfordAlphabet = "0123456789ABCDEFGHJKMNPQRSTVWXYZ"

// NewID 生成 SPEC §9.2.1 要求的 j_ + 26 位 Crockford Base32 ULID。
func NewID(now time.Time) string {
	var b [16]byte
	ms := uint64(now.UnixMilli())
	b[0] = byte(ms >> 40)
	b[1] = byte(ms >> 32)
	b[2] = byte(ms >> 24)
	b[3] = byte(ms >> 16)
	b[4] = byte(ms >> 8)
	b[5] = byte(ms)
	if _, err := rand.Read(b[6:]); err != nil {
		for i := 6; i < 16; i++ {
			b[i] = byte(now.UnixNano() >> (8 * uint(i-6)))
		}
	}
	var bits [130]byte
	for i := 0; i < 128; i++ {
		bits[2+i] = (b[i/8] >> (7 - uint(i%8))) & 1
	}
	out := make([]byte, 26)
	for i := 0; i < 26; i++ {
		var v byte
		for j := 0; j < 5; j++ {
			v = v<<1 | bits[i*5+j]
		}
		out[i] = crockfordAlphabet[v]
	}
	return "j_" + string(out)
}

// ValidID 报告 id 是否符合 j_ + 26 位 Crockford Base32。
func ValidID(id string) bool {
	if len(id) != 28 || id[0] != 'j' || id[1] != '_' {
		return false
	}
	for i := 2; i < len(id); i++ {
		if !isCrockford(id[i]) {
			return false
		}
	}
	return true
}

func isCrockford(c byte) bool {
	for i := 0; i < len(crockfordAlphabet); i++ {
		if crockfordAlphabet[i] == c {
			return true
		}
	}
	return false
}

// volumesOf 只对分卷包返回卷组信息；普通包返回 nil，避免界面显示「卷组 x/1」。
// first 与 missing 都是卷号（.001/.z01/.r00/.part1 里的数字），与前端契约一致。
func volumesOf(g extract.Group) *Volumes {
	if !g.IsVolume {
		return nil
	}
	v := &Volumes{IsVolume: true, First: 1, Total: g.Total, Missing: []int{}}
	if n, err := strconv.Atoi(volumeNumber(g.First)); err == nil {
		v.First = n
	}
	for _, missing := range g.Missing {
		if n, err := strconv.Atoi(volumeNumber(missing)); err == nil {
			v.Missing = append(v.Missing, n)
		}
	}
	return v
}

func volumeNumber(name string) string { return paths.VolumeNumber(name) }

func cloneJob(j *Job) *Job {
	if j == nil {
		return nil
	}
	cp := *j
	// 空切片必须保持非 nil：SPEC §9.2 要求 warnings / missing 是数组，
	// 序列化成 null 会让前端读 .length 时报错。
	cp.Source = append([]string{}, j.Source...)
	cp.Warnings = append([]Warning{}, j.Warnings...)
	cp.Deleted = append([]string{}, j.Deleted...)
	if j.Phase != nil {
		v := *j.Phase
		cp.Phase = &v
	}
	if j.Dest != nil {
		v := *j.Dest
		cp.Dest = &v
	}
	if j.Progress != nil {
		v := *j.Progress
		cp.Progress = &v
	}
	if j.CurrentFile != nil {
		v := *j.CurrentFile
		cp.CurrentFile = &v
	}
	if j.Error != nil {
		v := *j.Error
		cp.Error = &v
	}
	if j.Volumes != nil {
		v := *j.Volumes
		v.Missing = append([]int{}, j.Volumes.Missing...)
		cp.Volumes = &v
	}
	if j.StartedAt != nil {
		v := *j.StartedAt
		cp.StartedAt = &v
	}
	if j.EndedAt != nil {
		v := *j.EndedAt
		cp.EndedAt = &v
	}
	if j.Group != nil {
		g := *j.Group
		g.Members = append([]string(nil), j.Group.Members...)
		g.Missing = append([]string(nil), j.Group.Missing...)
		g.Snapshots = append([]extract.Snapshot(nil), j.Group.Snapshots...)
		cp.Group = &g
	}
	return &cp
}

func phaseString(p extract.Phase) *string {
	s := string(p)
	return &s
}

func timePtr(t time.Time) *time.Time { return &t }

func errorFrom(err error) *Error {
	return &Error{Code: "INTERNAL", Message: fmt.Sprint(err)}
}
