package job

import "easyzip/internal/extract"

const jobsFileVersion = 1

// jobsFile 是 users/<uid>/jobs.json 的文档。
type jobsFile struct {
	Version int         `json:"version"`
	Jobs    []jobRecord `json:"jobs"`
}

// jobRecord 在 Job 的接口字段之外带上执行期快照。Group 是入队时的卷组与
// dev/ino/size/mtime 快照，重启后删源仍按入队时身份核对。
type jobRecord struct {
	Job
	Group           *extract.Group `json:"group,omitempty"`
	BaseDir         string         `json:"baseDir,omitempty"`
	DestMode        string         `json:"destMode,omitempty"`
	DestDir         string         `json:"destDir,omitempty"`
	Encoding        string         `json:"encoding,omitempty"`
	SmartExtract    bool           `json:"smartExtract"`
	DeleteSource    bool           `json:"deleteSource"`
	TryVault        bool           `json:"tryVault"`
	VaultCategories []string       `json:"vaultCategories,omitempty"`
	LandingDev      uint64         `json:"landingDev,omitempty"`
	LandingIno      uint64         `json:"landingIno,omitempty"`
	LandingHasID    bool           `json:"landingHasID,omitempty"`

	CompressFormat string `json:"compressFormat,omitempty"`
	CompressLevel  int    `json:"compressLevel,omitempty"`
	SplitSize      string `json:"splitSize,omitempty"`
	CompressMethod string `json:"compressMethod,omitempty"`
	CompressSolid  *bool  `json:"compressSolid,omitempty"`
	CompressDict   string `json:"compressDict,omitempty"`
	TestAfter      bool   `json:"testAfter,omitempty"`
	PasswordSet    bool   `json:"passwordSet,omitempty"`
	PartPath       string `json:"partPath,omitempty"`
}

func toRecord(j *Job) jobRecord {
	cp := cloneJob(j)
	// 进度与当前文件不落盘（SPEC §8.1）。
	cp.Progress = nil
	cp.CurrentFile = nil
	return jobRecord{
		Job:             *cp,
		Group:           j.Group,
		BaseDir:         j.BaseDir,
		DestMode:        j.DestMode,
		DestDir:         j.DestDir,
		Encoding:        j.Encoding,
		SmartExtract:    j.SmartExtract,
		DeleteSource:    j.DeleteSource,
		TryVault:        j.TryVault,
		VaultCategories: append([]string(nil), j.VaultCategories...),
		LandingDev:      j.LandingDev,
		LandingIno:      j.LandingIno,
		LandingHasID:    j.LandingHasID,

		CompressFormat: j.CompressFormat,
		CompressLevel:  j.CompressLevel,
		SplitSize:      j.SplitSize,
		CompressMethod: j.CompressMethod,
		CompressSolid:  j.CompressSolid,
		CompressDict:   j.CompressDict,
		TestAfter:      j.TestAfter,
		PasswordSet:    j.PasswordSet,
		PartPath:       j.PartPath,
	}
}

func fromRecord(rec jobRecord) *Job {
	j := rec.Job
	j.Group = rec.Group
	j.BaseDir = rec.BaseDir
	j.DestMode = rec.DestMode
	j.DestDir = rec.DestDir
	j.Encoding = rec.Encoding
	j.SmartExtract = rec.SmartExtract
	j.DeleteSource = rec.DeleteSource
	j.TryVault = rec.TryVault
	j.VaultCategories = append([]string(nil), rec.VaultCategories...)
	j.LandingDev = rec.LandingDev
	j.LandingIno = rec.LandingIno
	j.LandingHasID = rec.LandingHasID
	j.CompressFormat = rec.CompressFormat
	j.CompressLevel = rec.CompressLevel
	j.SplitSize = rec.SplitSize
	j.CompressMethod = rec.CompressMethod
	j.CompressSolid = rec.CompressSolid
	j.CompressDict = rec.CompressDict
	j.TestAfter = rec.TestAfter
	j.PasswordSet = rec.PasswordSet
	j.PartPath = rec.PartPath
	j.Password = ""
	j.Progress = nil
	j.CurrentFile = nil
	if j.Warnings == nil {
		j.Warnings = []Warning{}
	}
	return &j
}
