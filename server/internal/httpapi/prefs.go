package httpapi

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"unicode/utf8"

	"easyzip/internal/apperr"
	"easyzip/internal/codepage"
	"easyzip/internal/identity"
	"easyzip/internal/store"
)

type prefsPatch struct {
	SmartExtract       *bool     `json:"smartExtract"`
	DeleteAfter        *bool     `json:"deleteAfter"`
	TryVault           *bool     `json:"tryVault"`
	TryVaultCategories *[]string `json:"tryVaultCategories"`
	Theme              *string   `json:"theme"`
	DefaultDir         *string   `json:"defaultDir"`
	Encoding           *string   `json:"encoding"`
}

func (s *Server) prefsUID(w http.ResponseWriter, r *http.Request) (string, bool) {
	if s.Store == nil {
		Fail(w, http.StatusServiceUnavailable, string(apperr.CodeInternal), "存储服务未配置", "反馈诊断信息")
		return "", false
	}
	id, ok := identity.FromContext(r.Context())
	if !ok {
		Fail(w, http.StatusUnauthorized, string(apperr.CodeAuthRequired), "缺少身份信息", "请从飞牛桌面打开本应用")
		return "", false
	}
	return strconv.Itoa(id.UID), true
}

// handlePrefsGet 实现 GET /api/prefs：返回该用户记住的开关与外观。
func (s *Server) handlePrefsGet(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.prefsUID(w, r)
	if !ok {
		return
	}
	prefs, err := s.Store.LoadPrefs(uid)
	if err != nil {
		FailApp(w, apperr.Wrap(err, "读取偏好失败"))
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: prefs})
}

// handlePrefsPut 实现 PUT /api/prefs。请求体可只带要改的字段；
// theme、encoding、defaultDir 在此校验，避免把非法值持久化。
func (s *Server) handlePrefsPut(w http.ResponseWriter, r *http.Request) {
	uid, ok := s.prefsUID(w, r)
	if !ok {
		return
	}
	var patch prefsPatch
	if err := json.NewDecoder(r.Body).Decode(&patch); err != nil {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "请求体不是合法 JSON", "检查偏好字段")
		return
	}
	if patch.Theme != nil && *patch.Theme != store.ThemeLight && *patch.Theme != store.ThemeDark {
		Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "主题取值不合法", "选择 light 或 dark")
		return
	}
	encoding := ""
	if patch.Encoding != nil {
		canon, valid := codepage.Canonical(*patch.Encoding)
		if !valid {
			Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "编码取值不合法", "选择自动或受支持的编码")
			return
		}
		encoding = canon
	}
	defaultDir := ""
	if patch.DefaultDir != nil {
		defaultDir = strings.TrimSpace(*patch.DefaultDir)
		if defaultDir != "" && !isAbsPath(defaultDir) {
			Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "默认目录必须是绝对路径", "选择一个已授权目录")
			return
		}
	}
	tryVaultCategories := []string{}
	if patch.TryVaultCategories != nil {
		seen := make(map[string]bool, len(*patch.TryVaultCategories))
		for _, raw := range *patch.TryVaultCategories {
			tag := strings.TrimSpace(raw)
			if tag == "" || seen[tag] {
				continue
			}
			if utf8.RuneCountInString(tag) > 64 {
				Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "密码库分类最多 64 个字符", "选择已有分类或缩短名称")
				return
			}
			seen[tag] = true
			tryVaultCategories = append(tryVaultCategories, tag)
		}
		if len(tryVaultCategories) > 20 {
			Fail(w, http.StatusBadRequest, string(apperr.CodeInvalidRequest), "最多选择 20 个分类", "减少分类数量")
			return
		}
	}
	prefs, err := s.Store.UpdatePrefs(uid, func(p *store.Prefs) error {
		if patch.SmartExtract != nil {
			p.SmartExtract = *patch.SmartExtract
		}
		if patch.DeleteAfter != nil {
			p.DeleteAfter = *patch.DeleteAfter
		}
		if patch.TryVault != nil {
			p.TryVault = *patch.TryVault
		}
		if patch.TryVaultCategories != nil {
			p.TryVaultCategories = tryVaultCategories
		}
		if patch.Theme != nil {
			p.Theme = *patch.Theme
		}
		if patch.Encoding != nil {
			p.Encoding = encoding
		}
		if patch.DefaultDir != nil {
			p.DefaultDir = defaultDir
		}
		return nil
	})
	if err != nil {
		FailApp(w, apperr.Wrap(err, "保存偏好失败"))
		return
	}
	WriteJSON(w, http.StatusOK, Envelope{OK: true, Data: prefs})
}

// isAbsPath 同时接受 fnOS 的 / 开头路径与 Windows 开发机的盘符路径。
func isAbsPath(p string) bool {
	if strings.HasPrefix(p, "/") {
		return true
	}
	return len(p) >= 3 && p[1] == ':' && (p[2] == '\\' || p[2] == '/')
}
