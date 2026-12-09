package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"
)

const archiveMetaVersion = 1

// PasswordBinding 是某个压缩包记住的密码库条目。Fingerprint 是
// ArchiveMeta.Passwords 的键：首卷字节数加上首 1 MiB 的 SHA-256
// （GLOSSARY.md「内容指纹」；SPEC §10.1）。
type PasswordBinding struct {
	EntryID   string    `json:"entryId"`
	LastHitAt time.Time `json:"lastHitAt"`
}

// ArchiveMeta 是每用户唯一的按包记忆文件。编码与密码两段始终在同一个文档里，
// 写入者无法只更新其中一段（SPEC §15 C3）。
type ArchiveMeta struct {
	Version   int                        `json:"version"`
	Encoding  map[string]string          `json:"encoding"`
	Passwords map[string]PasswordBinding `json:"passwords"`
}

// NewArchiveMeta 返回空的、已归一化的文档。
func NewArchiveMeta() ArchiveMeta {
	return ArchiveMeta{
		Version:   archiveMetaVersion,
		Encoding:  make(map[string]string),
		Passwords: make(map[string]PasswordBinding),
	}
}

// LoadArchiveMeta 返回每用户按包记忆。文件不存在返回空文档；文件损坏则移到
// 一旁并重建为空文档。
func (s *Store) LoadArchiveMeta(uid string) (ArchiveMeta, error) {
	var out ArchiveMeta
	err := s.withLock(uid, func(dir string) error {
		m, err := loadArchiveMetaLocked(dir)
		if err != nil {
			return err
		}
		out = m
		return nil
	})
	return out, err
}

// UpdateArchiveMeta 对唯一的 archive-meta 文档执行加锁读改写。两段在同一次
// 原子替换里写入。
func (s *Store) UpdateArchiveMeta(uid string, fn func(*ArchiveMeta) error) error {
	if fn == nil {
		return fmt.Errorf("store: nil archive-meta update")
	}
	return s.withLock(uid, func(dir string) error {
		m, err := loadArchiveMetaLocked(dir)
		if err != nil {
			return err
		}
		if err := fn(&m); err != nil {
			return err
		}
		m.normalize()
		return writeJSONFileLocked(dir, FileArchiveMeta, m)
	})
}

// SetEncoding 记录某个压缩包的手动编码。空的 encoding 会删除条目，让该包
// 回到自动探测。
func (s *Store) SetEncoding(uid, fingerprint, encoding string) error {
	if fingerprint == "" {
		return fmt.Errorf("store: empty content fingerprint")
	}
	return s.UpdateArchiveMeta(uid, func(m *ArchiveMeta) error {
		if encoding == "" {
			delete(m.Encoding, fingerprint)
			return nil
		}
		m.Encoding[fingerprint] = encoding
		return nil
	})
}

// BindPassword 记住哪个密码库条目打开过某个压缩包。
func (s *Store) BindPassword(uid, fingerprint, entryID string, at time.Time) error {
	if fingerprint == "" || entryID == "" {
		return fmt.Errorf("store: empty password binding")
	}
	return s.UpdateArchiveMeta(uid, func(m *ArchiveMeta) error {
		m.Passwords[fingerprint] = PasswordBinding{EntryID: entryID, LastHitAt: at}
		return nil
	})
}

// TouchPassword 更新已有绑定的 lastHitAt；没有绑定时什么也不做。
func (s *Store) TouchPassword(uid, fingerprint string, at time.Time) error {
	if fingerprint == "" {
		return fmt.Errorf("store: empty content fingerprint")
	}
	return s.UpdateArchiveMeta(uid, func(m *ArchiveMeta) error {
		b, ok := m.Passwords[fingerprint]
		if !ok {
			return nil
		}
		b.LastHitAt = at
		m.Passwords[fingerprint] = b
		return nil
	})
}

// Encoding 返回某个内容指纹记住的手动编码；没有记忆时返回 false。
func (s *Store) Encoding(uid, fingerprint string) (string, bool, error) {
	if fingerprint == "" {
		return "", false, nil
	}
	m, err := s.LoadArchiveMeta(uid)
	if err != nil {
		return "", false, err
	}
	enc, ok := m.LookupEncoding(fingerprint)
	return enc, ok, nil
}

// LookupEncoding 返回某个内容指纹的手动编码。
func (m ArchiveMeta) LookupEncoding(fingerprint string) (string, bool) {
	if m.Encoding == nil {
		return "", false
	}
	v, ok := m.Encoding[fingerprint]
	return v, ok
}

// LookupPassword 返回某个内容指纹记住的密码库绑定。
func (m ArchiveMeta) LookupPassword(fingerprint string) (PasswordBinding, bool) {
	if m.Passwords == nil {
		return PasswordBinding{}, false
	}
	v, ok := m.Passwords[fingerprint]
	return v, ok
}

// loadArchiveMetaLocked 必须在持有用户锁时调用。
func loadArchiveMetaLocked(dir string) (ArchiveMeta, error) {
	data, found, err := readFilePath(filepath.Join(dir, string(FileArchiveMeta)))
	if err != nil {
		return NewArchiveMeta(), err
	}
	if !found {
		return NewArchiveMeta(), nil
	}
	var m ArchiveMeta
	if err := json.Unmarshal(data, &m); err != nil {
		if _, qerr := quarantine(dir, FileArchiveMeta); qerr != nil {
			return NewArchiveMeta(), qerr
		}
		m = NewArchiveMeta()
		if werr := writeJSONFileLocked(dir, FileArchiveMeta, m); werr != nil {
			return m, werr
		}
		return m, nil
	}
	if m.Version == 0 {
		m.Version = archiveMetaVersion
	}
	if m.Version != archiveMetaVersion {
		return NewArchiveMeta(), fmt.Errorf("store: unsupported archive-meta version %d", m.Version)
	}
	if m.Encoding == nil {
		m.Encoding = make(map[string]string)
	}
	if m.Passwords == nil {
		m.Passwords = make(map[string]PasswordBinding)
	}
	return m, nil
}

func (m *ArchiveMeta) normalize() {
	if m.Version == 0 {
		m.Version = archiveMetaVersion
	}
	if m.Encoding == nil {
		m.Encoding = make(map[string]string)
	}
	if m.Passwords == nil {
		m.Passwords = make(map[string]PasswordBinding)
	}
}
