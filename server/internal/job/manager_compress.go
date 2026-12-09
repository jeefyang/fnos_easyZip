package job

import (
	"context"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/compress"
)

// compressFormats 是首版支持的 12 种输出格式（SPEC §7.1）。
var compressFormats = map[string]bool{
	"7z": true, "zip": true, "tar": true,
	"gz": true, "bz2": true, "xz": true,
	"tar.zst": true, "tar.lz4": true, "tar.br": true,
	"zst": true, "lz4": true, "br": true,
}

// submitCompress 校验并建一个压缩作业（SPEC §9.2.2）。
func (m *Manager) submitCompress(ctx context.Context, uid int, req SubmitRequest) (SubmitResult, error) {
	out := SubmitResult{Jobs: []*Job{}, Rejected: []Rejected{}}
	if m.comp == nil {
		return out, apperr.New(apperr.CodeInternal, "压缩服务未配置", "反馈诊断信息")
	}
	format := strings.ToLower(strings.TrimSpace(req.Format))
	if !compressFormats[format] {
		return out, apperr.New(apperr.CodeUnsupportedFormat, "不支持这种压缩格式", "选择首版支持的 12 种格式")
	}
	if req.Level < 0 || req.Level > 9 {
		return out, apperr.New(apperr.CodeInvalidRequest, "压缩级别不合法", "级别范围是 0–9")
	}
	if req.SplitSize < 0 {
		return out, apperr.New(apperr.CodeInvalidRequest, "分卷大小不合法", "使用非负字节数，0 表示不分卷")
	}
	if req.SplitSize > 0 && format != "7z" && format != "zip" {
		return out, apperr.New(apperr.CodeSplitUnsupported, "该格式不支持分卷", "只有 7z 与 zip 支持分卷")
	}
	if req.DeleteSource {
		return out, apperr.New(apperr.CodeInvalidRequest, "首版不支持压缩后删除源", "保留源文件")
	}
	method := strings.ToLower(strings.TrimSpace(req.Method))
	if method != "" && method != "lzma2" && method != "deflate" {
		return out, apperr.New(apperr.CodeInvalidRequest, "压缩方法不合法", "选择 lzma2 或 deflate")
	}
	dictionary := ""
	if req.Dictionary != nil {
		dictionary = strings.TrimSpace(*req.Dictionary)
		if dictionary != "" && !validDictionary(dictionary) {
			return out, apperr.New(apperr.CodeInvalidRequest, "字典大小不合法", "例如 16m、64m、256m")
		}
	}
	password := ""
	if req.Password != nil {
		password = *req.Password
		if len(password) > 1024 {
			return out, apperr.New(apperr.CodeInvalidRequest, "密码过长", "密码不超过 1024 字节")
		}
		if password != "" && format != "7z" && format != "zip" {
			return out, apperr.New(apperr.CodeInvalidRequest, "该格式不支持密码", "只有 7z 与 zip 支持加密")
		}
	}
	if len(req.Sources) == 0 {
		return out, apperr.New(apperr.CodeInvalidRequest, "至少选择一个来源", "选择文件或文件夹")
	}
	sources := make([]string, 0, len(req.Sources))
	for _, s := range req.Sources {
		if strings.TrimSpace(s) == "" || !filepath.IsAbs(s) {
			return out, apperr.New(apperr.CodeInvalidRequest, "来源路径不合法", "使用绝对路径")
		}
		sources = append(sources, s)
	}
	dest := strings.TrimSpace(req.Dest)
	if !filepath.IsAbs(dest) {
		return out, apperr.New(apperr.CodeInvalidRequest, "输出路径必须是绝对路径", "选择一个已授权目录")
	}
	base := filepath.Base(dest)
	if base == "" || base == "." || base == string(filepath.Separator) {
		return out, apperr.New(apperr.CodeInvalidRequest, "输出文件名不合法", "指定一个文件名")
	}
	destDir := filepath.Dir(dest)

	if m.access == nil {
		return out, apperr.New(apperr.CodeInternal, "授权服务未配置", "反馈诊断信息")
	}
	readResults, writeResults, err := m.access.CheckAccess(ctx, uid, sources, []string{destDir})
	if err != nil {
		return out, err
	}
	for i := range readResults {
		if readResults[i].Err != nil {
			return out, readResults[i].Err
		}
	}
	if len(writeResults) != 1 {
		return out, apperr.New(apperr.CodeInternal, "输出目录授权结果不完整", "反馈诊断信息")
	}
	if writeResults[0].Err != nil {
		return out, writeResults[0].Err
	}
	realDir := writeResults[0].Path
	if realDir == "" {
		return out, apperr.New(apperr.CodeInternal, "输出目录解析异常", "反馈诊断信息")
	}
	st, statErr := os.Stat(realDir)
	if statErr != nil || !st.IsDir() {
		return out, apperr.New(apperr.CodeDestNotWritable, "输出目录不可写", "检查目标目录权限或磁盘状态")
	}
	final := filepath.Join(realDir, base)
	if st, statErr := os.Stat(final); statErr == nil && st.IsDir() {
		return out, apperr.New(apperr.CodeDestNotWritable, "输出路径已被目录占用", "换一个文件名")
	}

	split := ""
	if req.SplitSize > 0 {
		split = strconv.FormatInt(req.SplitSize, 10)
	}
	var solid *bool
	if req.Solid != nil {
		v := *req.Solid
		solid = &v
	}

	m.mu.Lock()
	defer m.mu.Unlock()
	if err := m.ensureLoadedLocked(uid); err != nil {
		return out, err
	}
	if m.findActiveDestLocked(uid, final) != "" {
		return out, apperr.New(apperr.CodeDuplicateJob, "相同输出已在队列", "等待该任务完成或换一个文件名")
	}
	now := m.now().UTC()
	j := &Job{
		ID:             m.idgen(now),
		OwnerUID:       uid,
		Kind:           KindCompress,
		State:          StateQueued,
		Name:           base,
		Source:         append([]string(nil), sources...),
		Dest:           &final,
		Order:          m.nextOrderLocked(uid),
		Warnings:       []Warning{},
		CreatedAt:      now,
		BaseDir:        realDir,
		DestDir:        realDir,
		CompressFormat: format,
		CompressLevel:  req.Level,
		SplitSize:      split,
		CompressMethod: method,
		CompressSolid:  solid,
		CompressDict:   dictionary,
		TestAfter:      req.TestAfter,
		Password:       password,
		PasswordSet:    password != "",
	}
	m.jobs[j.ID] = j
	m.userJobs[uid] = append(m.userJobs[uid], j.ID)
	if err := m.persistLocked(uid); err != nil {
		delete(m.jobs, j.ID)
		m.userJobs[uid] = removeIDs(m.userJobs[uid], []string{j.ID})
		return out, err
	}
	m.wakeLocked()
	out.Jobs = append(out.Jobs, cloneJob(j))
	return out, nil
}

// findActiveDestLocked 报告同用户是否已有指向同一输出路径的活动压缩作业。
func (m *Manager) findActiveDestLocked(uid int, dest string) string {
	for _, id := range m.userJobs[uid] {
		j := m.jobs[id]
		if j == nil || j.Kind != KindCompress || !j.State.Active() || j.Dest == nil {
			continue
		}
		if *j.Dest == dest {
			return id
		}
	}
	return ""
}

// validDictionary 只接受 数字+可选单位，避免把任意字符串拼进 7zz 参数。
func validDictionary(s string) bool {
	if s == "" {
		return false
	}
	unit := strings.ToLower(s[len(s)-1:])
	digits := s
	if unit >= "a" && unit <= "z" {
		if !strings.Contains("bkmg", unit) {
			return false
		}
		digits = s[:len(s)-1]
	}
	if digits == "" {
		return false
	}
	for i := 0; i < len(digits); i++ {
		if digits[i] < '0' || digits[i] > '9' {
			return false
		}
	}
	return true
}

// compressRequest 把任务字段转成压缩服务请求。
func (m *Manager) compressRequest(j *Job) compress.Request {
	req := compress.Request{
		JobID:      j.ID,
		UID:        j.OwnerUID,
		Sources:    append([]string(nil), j.Source...),
		Format:     j.CompressFormat,
		Level:      j.CompressLevel,
		Password:   j.Password,
		SplitSize:  j.SplitSize,
		Method:     j.CompressMethod,
		Solid:      j.CompressSolid,
		Dictionary: j.CompressDict,
		TestAfter:  j.TestAfter,
	}
	if j.Dest != nil {
		req.Dest = *j.Dest
	}
	return req
}
