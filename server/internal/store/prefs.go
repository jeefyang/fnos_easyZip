package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
)

const (
	// ThemeLight is the default UI theme.
	ThemeLight = "light"
	// ThemeDark selects the dark UI theme.
	ThemeDark = "dark"
	// EncodingAuto means the engine should detect the filename encoding.
	EncodingAuto = "auto"
)

// Prefs is the per-user preference document. Its JSON field names are the
// public API contract from SPEC §9.2; do not rename them.
type Prefs struct {
	SmartExtract bool   `json:"smartExtract"`
	DeleteAfter  bool   `json:"deleteAfter"`
	Theme        string `json:"theme"`
	DefaultDir   string `json:"defaultDir"`
	Encoding     string `json:"encoding"`
}

// DefaultPrefs returns the defaults used when no prefs file exists and for
// fields omitted from an older file. smartExtract defaults true and
// deleteAfter defaults false (SPEC §6 and §9.2).
func DefaultPrefs() Prefs {
	return Prefs{
		SmartExtract: true,
		DeleteAfter:  false,
		Theme:        ThemeLight,
		DefaultDir:   "",
		Encoding:     EncodingAuto,
	}
}

// LoadPrefs returns the stored preferences, filling missing fields with
// defaults. A missing file yields defaults. A corrupt file is moved aside
// with a .bad-<timestamp> suffix and rebuilt with defaults.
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

// SavePrefs replaces the whole preference document. Empty theme/encoding
// values are normalized to their defaults; explicit false booleans are kept.
func (s *Store) SavePrefs(uid string, p Prefs) error {
	p.normalize()
	return s.withLock(uid, func(dir string) error {
		return writeJSONFileLocked(dir, FilePrefs, p)
	})
}

// UpdatePrefs performs a locked read-modify-write. The callback starts from
// the stored document (or defaults if absent) and must not retain p.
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

// loadPrefsLocked must be called with the user lock held.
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

// prefsWire distinguishes "field absent" from an explicit false/empty value
// when merging an older prefs document onto the defaults.
type prefsWire struct {
	SmartExtract *bool   `json:"smartExtract"`
	DeleteAfter  *bool   `json:"deleteAfter"`
	Theme        *string `json:"theme"`
	DefaultDir   *string `json:"defaultDir"`
	Encoding     *string `json:"encoding"`
}

func decodePrefs(data []byte) (Prefs, error) {
	p := DefaultPrefs()
	var w prefsWire
	if err := json.Unmarshal(data, &w); err != nil {
		return p, err
	}
	if w.SmartExtract != nil {
		p.SmartExtract = *w.SmartExtract
	}
	if w.DeleteAfter != nil {
		p.DeleteAfter = *w.DeleteAfter
	}
	if w.Theme != nil {
		p.Theme = *w.Theme
	}
	if w.DefaultDir != nil {
		p.DefaultDir = *w.DefaultDir
	}
	if w.Encoding != nil {
		p.Encoding = *w.Encoding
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
}
