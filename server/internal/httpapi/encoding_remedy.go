package httpapi

import (
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"sync"

	"easyzip/internal/apperr"
	"easyzip/internal/authz"
	"easyzip/internal/codepage"
	"easyzip/internal/identity"
	"easyzip/internal/job"
	"easyzip/internal/paths"
)

// remedyPreviewLimit 是 dry-run 返回的改名条目上限（SPEC §6.7）。
const remedyPreviewLimit = 200

// remedyMu 串行执行补救 rename，避免同一棵目录树被并发扫描与改名。
var remedyMu sync.Mutex

type remedyItem struct {
	// NameRaw 是原始文件名的字节（JSON 为 base64）；旧名不是合法 UTF-8，
	// 无法直接作为文本展示，界面只展示 base64 前缀与修复后的目标名。
	NameRaw []byte `json:"nameRaw"`
	To      string `json:"to"`
}

type remedyPlanData struct {
	JobID      string       `json:"jobId"`
	Target     string       `json:"target"`
	Encoding   string       `json:"encoding"`
	Confidence float64      `json:"confidence"`
	NeedsFix   bool         `json:"needsFix"`
	Suspected  bool         `json:"suspected"`
	Manual     bool         `json:"manual"`
	Allowed    bool         `json:"allowed"`
	Total      int          `json:"total"`
	Skipped    int          `json:"skipped"`
	Items      []remedyItem `json:"items"`
	Message    string       `json:"message,omitempty"`
}

// remedyJob 取出已完成解压任务及其目标目录，并校验调用者对该目录有写权限。
func (s *Server) remedyJob(w http.ResponseWriter, r *http.Request) (*identity.Identity, *job.Job, string, bool) {
	id, ok := s.jobsReady(w, r)
	if !ok {
		return nil, nil, "", false
	}
	j, err := s.Jobs.Get(id.UID, r.PathValue("id"), id.IsAdmin)
	if err != nil {
		FailApp(w, err)
		return nil, nil, "", false
	}
	if j.Kind != job.KindExtract {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "只有解压任务可以修复文件名", "选择一条解压任务")
		return nil, nil, "", false
	}
	if j.State != job.StateDone {
		Fail(w, http.StatusConflict, string(apperr.CodeJobStateConflict), "任务尚未完成", "等任务结束后再修复")
		return nil, nil, "", false
	}
	if j.Dest == nil || *j.Dest == "" {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "任务没有解压产物", "刷新任务详情后重试")
		return nil, nil, "", false
	}
	real, err := s.authorize(r.Context(), authz.OpWrite, *j.Dest)
	if err != nil {
		FailApp(w, err)
		return nil, nil, "", false
	}
	info, err := os.Stat(real[0])
	if err != nil || !info.IsDir() {
		Fail(w, http.StatusNotFound, string(apperr.CodePathNotFound), "解压目录不存在", "可能已被移动或删除")
		return nil, nil, "", false
	}
	return id, j, real[0], true
}

// handleEncodingPlan 实现补救入口的 dry-run：列出前 200 条改名与总数，
// 不改动磁盘。encoding 查询参数用于预览手动强制某一编码。
func (s *Server) handleEncodingPlan(w http.ResponseWriter, r *http.Request) {
	_, j, target, ok := s.remedyJob(w, r)
	if !ok {
		return
	}
	manual, bad := parseEncoding(r.URL.Query().Get("encoding"))
	if bad {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件名编码取值不合法", "选择自动或受支持的编码")
		return
	}
	stem := remedyStem(j)
	plan, err := codepage.ScanDir(target, stem, manual, remedyPreviewLimit)
	if err != nil {
		FailApp(w, apperr.Wrap(err, "读取解压目录失败"))
		return
	}
	allowed := (plan.Manual || plan.NeedsFix) && plan.Total > 0
	data := remedyPlanData{
		JobID:      j.ID,
		Target:     target,
		Encoding:   plan.Encoding,
		Confidence: plan.Confidence,
		NeedsFix:   plan.NeedsFix,
		Suspected:  plan.Suspected,
		Manual:     plan.Manual,
		Allowed:    allowed,
		Items:      []remedyItem{},
	}
	if allowed {
		data.Total = plan.Total
		data.Skipped = plan.Skipped
		for _, rename := range plan.Items {
			data.Items = append(data.Items, remedyItem{
				NameRaw: []byte(filepath.Base(rename.From)),
				To:      filepath.Base(rename.To),
			})
		}
	} else {
		switch {
		case plan.Total == 0 && plan.Skipped > 0:
			data.Message = "没有可安全改名的条目，部分文件名无法按所选编码解码或过长"
		case !plan.Manual && plan.Suspected:
			data.Message = "看起来像乱码但置信度不足，建议手动指定编码后再修复"
		case !plan.Manual && !plan.NeedsFix:
			data.Message = "看起来不像乱码，暂不需要修复；也可以手动指定编码后再试"
		default:
			data.Message = "没有需要改名的条目"
		}
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: data})
}

// handleEncodingApply 执行补救 rename。confirm 必须为 true；自动检测置信度
// 低于 0.7 时拒绝，避免把正常文件名改成别的编码。
func (s *Server) handleEncodingApply(w http.ResponseWriter, r *http.Request) {
	id, j, target, ok := s.remedyJob(w, r)
	if !ok {
		return
	}
	var body struct {
		Encoding string `json:"encoding"`
		Confirm  bool   `json:"confirm"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求体不是合法 JSON", "检查 encoding 与 confirm")
		return
	}
	if !body.Confirm {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "需要确认后执行", "先 dry-run 再带 confirm:true 提交")
		return
	}
	manual, bad := parseEncoding(body.Encoding)
	if bad {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "文件名编码取值不合法", "选择自动或受支持的编码")
		return
	}
	stem := remedyStem(j)
	plan, err := codepage.ScanDir(target, stem, manual, remedyPreviewLimit)
	if err != nil {
		FailApp(w, apperr.Wrap(err, "读取解压目录失败"))
		return
	}
	if manual == "" && !plan.NeedsFix {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest),
			"看起来不像乱码，已拒绝修复", "如需强制修复，请指定文件名编码")
		return
	}
	if plan.Total == 0 {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest),
			"没有可安全改名的条目", "检查文件名是否超长或无法按所选编码解码")
		return
	}

	remedyMu.Lock()
	report, err := codepage.FixDir(target, stem, manual)
	remedyMu.Unlock()
	if err != nil {
		FailApp(w, apperr.Wrap(err, "重命名失败"))
		return
	}
	// 手动选择按包记住；源包已删时无法计算指纹，忽略即可。
	if manual != "" && manual != "utf-8" && s.Store != nil && len(j.Source) > 0 {
		if fp := s.fingerprintOf(j.Source[0]); fp != "" {
			_ = s.Store.SetEncoding(strconv.Itoa(id.UID), fp, manual)
		}
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{
		"jobId":    j.ID,
		"encoding": report.Encoding,
		"planned":  report.Planned,
		"applied":  report.Applied,
		"skipped":  report.Skipped,
		"failed":   report.Failed,
	}})
}

func remedyStem(j *job.Job) []byte {
	if len(j.Source) == 0 {
		return nil
	}
	return []byte(paths.PackageStem(j.Source[0]))
}
