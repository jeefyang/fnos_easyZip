package store

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
)

const (
	// ThemeLight 是默认界面主题。
	ThemeLight = "light"
	// ThemeDark 选择深色界面主题。
	ThemeDark = "dark"
	// EncodingAuto 表示由引擎自动探测文件名编码。
	EncodingAuto = "auto"
)

// Prefs 是每用户偏好文档。JSON 字段名是 SPEC §9.2 的公开接口契约，不要改名。
type Prefs struct {
	SmartExtract       bool     `json:"smartExtract"`
	DeleteAfter        bool     `json:"deleteAfter"`
	TryVault           bool     `json:"tryVault"`
	TryVaultCategories []string `json:"tryVaultCategories"`
	Theme              string   `json:"theme"`
	DefaultDir         string   `json:"defaultDir"`
	Encoding           string   `json:"encoding"`
}

// DefaultPrefs 返回没有偏好文件、以及旧文件缺字段时使用的默认值。
// smartExtract 与 tryVault 默认开启，deleteAfter 默认关闭（SPEC §6、§9.2）。
func DefaultPrefs() Prefs {
	return Prefs{
		SmartExtract:       true,
		DeleteAfter:        false,
		TryVault:           true,
		TryVaultCategories: []string{},
		Theme:              ThemeLight,
		DefaultDir:         "",
		Encoding:           EncodingAuto,
	}
}

// LoadPrefs 返回已存储的偏好，缺失字段用默认值补齐。文件不存在返回默认值；
// 文件损坏则改名为 .bad-<时间戳> 备份，并用默认值重建。
func (s *Store) LoadPrefs(uid string) (Prefs, error) {
	var out Prefs
	err := s.withLock(uid, func(dir string) error {
		p, err := loadPrefsLocked(dir)
		if err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// SavePrefs 整体替换偏好文档。空的 theme/encoding 会归一化为默认值；显式的
// false 布尔值原样保留。
func (s *Store) SavePrefs(uid string, p Prefs) error {
	p.normalize()
	return s.withLock(uid, func(dir string) error {
		return writeJSONFileLocked(dir, FilePrefs, p)
	})
}

// UpdatePrefs 执行加锁的读改写。回调从已存储的文档开始（不存在则为默认值），
// 且不得保留 p 的引用。
func (s *Store) UpdatePrefs(uid string, fn func(*Prefs) error) (Prefs, error) {
	var out Prefs
	if fn == nil {
		return out, fmt.Errorf("store: nil prefs update")
	}
	err := s.withLock(uid, func(dir string) error {
		p, err := loadPrefsLocked(dir)
		if err != nil {
			return err
		}
		if err := fn(&p); err != nil {
			return err
		}
		p.normalize()
		if err := writeJSONFileLocked(dir, FilePrefs, p); err != nil {
			return err
		}
		out = p
		return nil
	})
	return out, err
}

// loadPrefsLocked 必须在持有用户锁时调用。
func loadPrefsLocked(dir string) (Prefs, error) {
	data, found, err := readFilePath(filepath.Join(dir, string(FilePrefs)))
	if err != nil {
		return Prefs{}, err
	}
	if !found {
		return DefaultPrefs(), nil
	}
	p, err := decodePrefs(data)
	if err == nil {
		return p, nil
	}
	if _, qerr := quarantine(dir, FilePrefs); qerr != nil {
		return DefaultPrefs(), qerr
	}
	p = DefaultPrefs()
	if werr := writeJSONFileLocked(dir, FilePrefs, p); werr != nil {
		return p, werr
	}
	return p, nil
}

// decodePrefs 把文档解码到默认值之上：缺失字段保留默认值，显式 false 与空串
// 按原值处理。JSON null 不是有效文档，交给调用方隔离重建。
func decodePrefs(data []byte) (Prefs, error) {
	p := DefaultPrefs()
	if bytes.Equal(bytes.TrimSpace(data), []byte("null")) {
		return p, errors.New("store: prefs is null")
	}
	if err := json.Unmarshal(data, &p); err != nil {
		return p, err
	}
	p.normalize()
	return p, nil
}

func (p *Prefs) normalize() {
	if p.Theme == "" {
		p.Theme = ThemeLight
	}
	if p.Encoding == "" {
		p.Encoding = EncodingAuto
	}
	if p.TryVaultCategories == nil {
		p.TryVaultCategories = []string{}
	}
}
