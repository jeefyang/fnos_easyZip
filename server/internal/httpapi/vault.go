package httpapi

import (
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"mime"
	"net/http"
	"strconv"
	"strings"

	"easyzip/internal/apperr"
	"easyzip/internal/identity"
	"easyzip/internal/vault"
)

type vaultCreateRequest struct {
	Name      string   `json:"name"`
	Password  string   `json:"password"`
	Tags      []string `json:"tags"`
	Note      string   `json:"note"`
	Overwrite bool     `json:"overwrite"`
}

func (s *Server) vaultUID(w http.ResponseWriter, r *http.Request) (string, bool) {
	id, ok := identity.FromContext(r.Context())
	if !ok || id.UID <= 0 {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return "", false
	}
	return strconv.Itoa(id.UID), true
}

func (s *Server) handleVaultList(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	entries, err := s.Vault.List(uid)
	if err != nil {
		s.failVault(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: entries})
}

func (s *Server) handleVaultCreate(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	var req vaultCreateRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查条目字段后重试")
		return
	}
	overwrite := req.Overwrite || parseBool(r.URL.Query().Get("overwrite"))
	entry, err := s.Vault.Create(uid, vault.Entry{
		Name:     req.Name,
		Password: req.Password,
		Tags:     req.Tags,
		Note:     req.Note,
	}, overwrite)
	if err != nil {
		s.failVault(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"entry": entry}})
}

func (s *Server) handleVaultDelete(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	id := r.PathValue("id")
	if id == "" {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "缺少条目 id", "刷新后重试")
		return
	}
	if err := s.Vault.Delete(uid, id); err != nil {
		s.failVault(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"deleted": true}})
}

type vaultBatchDeleteRequest struct {
	IDs []string `json:"ids"`
}

func (s *Server) handleVaultDeleteMany(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	var req vaultBatchDeleteRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查条目 id 后重试")
		return
	}
	if len(req.IDs) == 0 {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "缺少条目 id", "至少选择一个条目")
		return
	}
	deleted, err := s.Vault.DeleteMany(uid, req.IDs)
	if err != nil {
		s.failVault(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"deleted": deleted}})
}

type vaultCategoryRequest struct {
	IDs      []string `json:"ids"`
	Category string   `json:"category"`
}

func (s *Server) handleVaultCategory(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	var req vaultCategoryRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求格式不正确", "检查分类字段后重试")
		return
	}
	if len(req.IDs) == 0 {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "缺少条目 id", "至少选择一个条目")
		return
	}
	updated, err := s.Vault.SetCategory(uid, req.IDs, req.Category)
	if err != nil {
		s.failVault(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: map[string]any{"updated": updated}})
}

func (s *Server) handleVaultImport(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	data, format, overwrite, err := readVaultImport(r)
	if err != nil {
		s.failVault(w, err)
		return
	}
	res, err := s.Vault.Import(uid, data, format, overwrite)
	if err != nil {
		s.failVault(w, err)
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: res})
}

func (s *Server) handleVaultExport(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.vaultUID(w, r)
	if !ok {
		return
	}
	exp, err := s.Vault.Export(uid)
	if err != nil {
		s.failVault(w, err)
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="easyzip-vault.json"`)
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: exp})
}

// readVaultImport 同时接受 multipart（字段 file）与原始请求体。
func readVaultImport(r *http.Request) ([]byte, string, bool, error) {
	queryOverwrite := parseBool(r.URL.Query().Get("overwrite"))
	ct, _, _ := mime.ParseMediaType(r.Header.Get("Content-Type"))

	if ct == "multipart/form-data" {
		if err := r.ParseMultipartForm(maxVaultImportBody); err != nil {
			return nil, "", false, &vault.ParseError{Message: "上传内容解析失败：" + err.Error()}
		}
		defer r.MultipartForm.RemoveAll()
		file, header, err := r.FormFile("file")
		if err != nil {
			return nil, "", false, &vault.ParseError{Message: "缺少 file 字段"}
		}
		defer file.Close()
		data, err := io.ReadAll(io.LimitReader(file, vault.MaxImportBytes+1))
		if err != nil {
			return nil, "", false, &vault.ParseError{Message: "读取上传文件失败：" + err.Error()}
		}
		if len(data) > vault.MaxImportBytes {
			return nil, "", false, &vault.ParseError{Message: "导入文件超过 10MB"}
		}
		format := strings.TrimSpace(r.FormValue("format"))
		if format == "" {
			format = vault.FormatFromName(header.Filename)
		}
		return data, format, queryOverwrite || parseBool(r.FormValue("overwrite")), nil
	}

	data, err := io.ReadAll(io.LimitReader(r.Body, vault.MaxImportBytes+1))
	if err != nil {
		return nil, "", false, &vault.ParseError{Message: "读取导入内容失败：" + err.Error()}
	}
	if len(data) > vault.MaxImportBytes {
		return nil, "", false, &vault.ParseError{Message: "导入文件超过 10MB"}
	}
	format := strings.TrimSpace(r.URL.Query().Get("format"))
	if format == "" {
		format = vault.NormalizeFormat(ct)
	}
	return data, format, queryOverwrite, nil
}

func parseBool(v string) bool {
	switch strings.ToLower(strings.TrimSpace(v)) {
	case "1", "true", "yes", "on":
		return true
	default:
		return false
	}
}

func (s *Server) failVault(w http.ResponseWriter, err error) {
	var ie *vault.InvalidError
	switch {
	case errors.As(err, &ie):
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), ie.Message, "修改或检查文件后重试")
	case errors.Is(err, vault.ErrNameExists):
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "同名条目已存在", "确认覆盖后重试")
	case errors.Is(err, vault.ErrPasswordExists):
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "该密码已在密码库中", "直接使用已有条目，无需重复添加")
	case errors.Is(err, vault.ErrNotFound):
		Fail(w, http.StatusNotFound, string(apperr.CodePathNotFound), "密码库条目不存在", "刷新后重试")
	case errors.Is(err, vault.ErrTooManyEntries):
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "密码库最多 500 条", "删除不用的条目后重试")
	case errors.Is(err, vault.ErrMissingKey),
		errors.Is(err, vault.ErrInvalidKey),
		errors.Is(err, vault.ErrDecrypt),
		errors.Is(err, vault.ErrCorrupt):
		slog.Error("vault unavailable", "err", err)
		Fail(w, http.StatusInternalServerError, string(apperr.CodeInternal), "密码库无法读取", "检查 vault.key 与 vault.json，或从备份恢复")
	default:
		FailApp(w, err)
	}
}
