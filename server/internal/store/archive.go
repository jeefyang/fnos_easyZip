package store

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"time"
)

const archiveMetaVersion = 1

// PasswordBinding is one archive's remembered vault entry. Fingerprint is the
// key in ArchiveMeta.Passwords: first-volume size plus SHA-256 of the first
// 1 MiB (SPEC §5 glossary).
type PasswordBinding struct {
	EntryID   string    `json:"entryId"`
	LastHitAt time.Time `json:"lastHitAt"`
}

// ArchiveMeta is the single per-user file for archive-scoped memory. The
// encoding and passwords sections always live in this one document, so a
// writer cannot update one without the other (SPEC §15 C3).
type ArchiveMeta struct {
	Version   int                        `json:"version"`
	Encoding  map[string]string          `json:"encoding"`
	Passwords map[string]PasswordBinding `json:"passwords"`
}

// NewArchiveMeta returns an empty, normalized document.
func NewArchiveMeta() ArchiveMeta {
	return ArchiveMeta{
		Version:   archiveMetaVersion,
		Encoding:  make(map[string]string),
		Passwords: make(map[string]PasswordBinding),
	}
}

// LoadArchiveMeta returns the per-user archive memory. A missing file yields
// an empty document. A corrupt file is moved aside and rebuilt empty.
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

// UpdateArchiveMeta performs a locked read-modify-write of the single
// archive-meta document. Both sections are written in one atomic replace.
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

// SetEncoding records a manual encoding for one archive. An empty encoding
// removes the entry, returning the archive to automatic detection.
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

// BindPassword remembers which vault entry opened one archive.
func (s *Store) BindPassword(uid, fingerprint, entryID string, at time.Time) error {
	if fingerprint == "" || entryID == "" {
		return fmt.Errorf("store: empty password binding")
	}
	return s.UpdateArchiveMeta(uid, func(m *ArchiveMeta) error {
		m.Passwords[fingerprint] = PasswordBinding{EntryID: entryID, LastHitAt: at}
		return nil
	})
}

// TouchPassword updates lastHitAt for an existing binding and does nothing
// when the archive has no binding.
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

// LookupEncoding returns the manual encoding for a fingerprint.
func (m ArchiveMeta) LookupEncoding(fingerprint string) (string, bool) {
	if m.Encoding == nil {
		return "", false
	}
	v, ok := m.Encoding[fingerprint]
	return v, ok
}

// LookupPassword returns the remembered vault binding for a fingerprint.
func (m ArchiveMeta) LookupPassword(fingerprint string) (PasswordBinding, bool) {
	if m.Passwords == nil {
		return PasswordBinding{}, false
	}
	v, ok := m.Passwords[fingerprint]
	return v, ok
}

// loadArchiveMetaLocked must be called with the user lock held.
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
