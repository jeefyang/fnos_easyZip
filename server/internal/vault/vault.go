// Package vault 实现每用户密码库：AES-256-GCM 落盘、CRUD 与导入导出。
//
// 明文只存在于内存与接口响应；vault.json 只保存密文，vault.key 是独立的
// 32 字节随机密钥（SPEC §10.1、ADR-0003）。日志不脱敏是显式裁决，但本包
// 不主动记录密码。
package vault

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"easyzip/internal/store"
)

const (
	MaxEntries       = 500
	MaxNameRunes     = 64
	MaxTagRunes      = 64
	MaxPasswordBytes = 1024
	MaxTags          = 20

	SourceManual = "manual"
	SourceImport = "import"
)

// Entry 是密码库条目。JSON 字段名是 SPEC §9.2 的公开接口契约。
type Entry struct {
	ID         string   `json:"id"`
	Name       string   `json:"name"`
	Password   string   `json:"password"`
	Tags       []string `json:"tags"`
	Note       string   `json:"note"`
	CreatedAt  string   `json:"createdAt"`
	UpdatedAt  string   `json:"updatedAt,omitempty"`
	LastUsedAt string   `json:"lastUsedAt,omitempty"`
	UseCount   int      `json:"useCount"`
	Source     string   `json:"source"`
}

var (
	ErrNameExists     = errors.New("vault: name already exists")
	ErrPasswordExists = errors.New("vault: password already exists")
	ErrNotFound       = errors.New("vault: entry not found")
	ErrTooManyEntries = errors.New("vault: too many entries")
	ErrMissingKey     = errors.New("vault: vault exists but vault.key is missing")
	ErrInvalidKey     = errors.New("vault: vault.key must be 32 bytes")
	ErrDecrypt        = errors.New("vault: cannot decrypt vault")
	ErrCorrupt        = errors.New("vault: corrupt vault document")
)

// InvalidError 是条目字段或导入文件不合法。
type InvalidError struct {
	Message string
}

func (e *InvalidError) Error() string { return e.Message }

// ValidationError 与 ParseError 是 InvalidError 的语义别名。
type ValidationError = InvalidError
type ParseError = InvalidError

// Service 是每用户密码库。
type Service struct {
	store *store.Store
	keyMu sync.Mutex
}

// New 创建密码库服务。
func New(st *store.Store) *Service {
	return &Service{store: st}
}

// List 返回用户密码库条目，顺序与库内顺序一致。文件不存在返回空数组。
func (s *Service) List(uid string) ([]Entry, error) {
	entries, err := s.load(uid)
	if err != nil {
		return nil, err
	}
	if entries == nil {
		entries = []Entry{}
	}
	return entries, nil
}

// Get 按 id 查找条目。
func (s *Service) Get(uid, id string) (Entry, bool, error) {
	entries, err := s.List(uid)
	if err != nil {
		return Entry{}, false, err
	}
	for _, e := range entries {
		if e.ID == id {
			return e, true, nil
		}
	}
	return Entry{}, false, nil
}

// Create 新增条目；同名时只有 overwrite 为真才覆盖密码、标签与备注。
// 名称为空时自动命名为「密码」并保证不重名。密码与库内已有条目重复时
// 返回 ErrPasswordExists，避免同一密码反复入库。
func (s *Service) Create(uid string, in Entry, overwrite bool) (Entry, error) {
	in.ID = ""
	now := nowUTC()
	in.CreatedAt = now
	in.UpdatedAt = now
	in.LastUsedAt = ""
	in.UseCount = 0
	if in.Source == "" {
		in.Source = SourceManual
	}
	unnamed := strings.TrimSpace(in.Name) == ""
	if unnamed {
		in.Name = "密码"
	}
	if in.Password == "" {
		return Entry{}, &ValidationError{Message: "密码不能为空"}
	}
	if err := normalizeEntry(&in); err != nil {
		return Entry{}, err
	}
	if len(in.Tags) == 0 {
		in.Tags = []string{"default"}
	}

	key, err := s.ensureKey(uid)
	if err != nil {
		return Entry{}, err
	}
	var out Entry
	err = s.store.UpdateFile(uid, store.FileVault, func(old []byte, found bool) ([]byte, error) {
		entries, err := decodeEntries(key, old, found)
		if err != nil {
			return nil, err
		}
		if unnamed {
			in.Name = autoName(entries)
		}
		for i := range entries {
			if entries[i].Name != in.Name {
				continue
			}
			if !overwrite {
				return nil, ErrNameExists
			}
			for j := range entries {
				if j != i && entries[j].Password == in.Password {
					return nil, ErrPasswordExists
				}
			}
			updated := entries[i]
			updated.Password = in.Password
			updated.Tags = cloneTags(in.Tags)
			updated.Note = in.Note
			updated.UpdatedAt = now
			if updated.Source == "" {
				updated.Source = in.Source
			}
			entries[i] = updated
			out = updated
			return encryptEntries(key, entries)
		}
		for i := range entries {
			if in.Password != "" && entries[i].Password == in.Password {
				return nil, ErrPasswordExists
			}
		}
		if len(entries) >= MaxEntries {
			return nil, ErrTooManyEntries
		}
		id, err := newID()
		if err != nil {
			return nil, err
		}
		in.ID = id
		entries = append(entries, in)
		out = in
		return encryptEntries(key, entries)
	})
	if err != nil {
		return Entry{}, err
	}
	return out, nil
}

// Delete 删除条目。条目不存在返回 ErrNotFound。
func (s *Service) Delete(uid, id string) error {
	if id == "" {
		return ErrNotFound
	}
	if _, found, err := s.store.Read(uid, store.FileVault); err != nil {
		return err
	} else if !found {
		return ErrNotFound
	}
	key, err := s.readKey(uid)
	if err != nil {
		return err
	}
	return s.store.UpdateFile(uid, store.FileVault, func(old []byte, found bool) ([]byte, error) {
		if !found {
			return nil, ErrNotFound
		}
		entries, err := decodeEntries(key, old, true)
		if err != nil {
			return nil, err
		}
		for i := range entries {
			if entries[i].ID != id {
				continue
			}
			entries = append(entries[:i], entries[i+1:]...)
			return encryptEntries(key, entries)
		}
		return nil, ErrNotFound
	})
}

// DeleteMany 批量删除条目，返回实际删除数量。不存在的 id 忽略。
func (s *Service) DeleteMany(uid string, ids []string) (int, error) {
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			set[id] = true
		}
	}
	if len(set) == 0 {
		return 0, nil
	}
	if _, found, err := s.store.Read(uid, store.FileVault); err != nil {
		return 0, err
	} else if !found {
		return 0, nil
	}
	key, err := s.readKey(uid)
	if err != nil {
		return 0, err
	}
	deleted := 0
	err = s.store.UpdateFile(uid, store.FileVault, func(old []byte, found bool) ([]byte, error) {
		if !found {
			return nil, nil
		}
		entries, err := decodeEntries(key, old, true)
		if err != nil {
			return nil, err
		}
		kept := make([]Entry, 0, len(entries))
		for _, e := range entries {
			if set[e.ID] {
				deleted++
				continue
			}
			kept = append(kept, e)
		}
		if deleted == 0 {
			return old, nil
		}
		return encryptEntries(key, kept)
	})
	if err != nil {
		return 0, err
	}
	return deleted, nil
}

// SetCategory 把若干条目的分类替换为 category（空值按 default）。
func (s *Service) SetCategory(uid string, ids []string, category string) (int, error) {
	category = strings.TrimSpace(category)
	if category == "" {
		category = "default"
	}
	if utf8.RuneCountInString(category) > MaxTagRunes {
		return 0, &ValidationError{Message: fmt.Sprintf("分类最多 %d 个字符", MaxTagRunes)}
	}
	set := make(map[string]bool, len(ids))
	for _, id := range ids {
		if id != "" {
			set[id] = true
		}
	}
	if len(set) == 0 {
		return 0, nil
	}
	if _, found, err := s.store.Read(uid, store.FileVault); err != nil {
		return 0, err
	} else if !found {
		return 0, nil
	}
	key, err := s.readKey(uid)
	if err != nil {
		return 0, err
	}
	updated := 0
	now := nowUTC()
	err = s.store.UpdateFile(uid, store.FileVault, func(old []byte, found bool) ([]byte, error) {
		if !found {
			return nil, nil
		}
		entries, err := decodeEntries(key, old, true)
		if err != nil {
			return nil, err
		}
		for i := range entries {
			if !set[entries[i].ID] {
				continue
			}
			entries[i].Tags = []string{category}
			entries[i].UpdatedAt = now
			updated++
		}
		if updated == 0 {
			return old, nil
		}
		return encryptEntries(key, entries)
	})
	if err != nil {
		return 0, err
	}
	return updated, nil
}

// Touch 更新条目的 lastUsedAt 并累加使用次数。条目已不存在时什么也不做。
func (s *Service) Touch(uid, id string, at time.Time) error {
	if id == "" {
		return nil
	}
	return s.touchMatching(uid, func(e Entry) bool { return e.ID == id }, at)
}

// TouchPassword 把明文密码匹配的条目记为已使用；条目不存在时什么也不做。
func (s *Service) TouchPassword(uid, password string, at time.Time) error {
	if password == "" {
		return nil
	}
	return s.touchMatching(uid, func(e Entry) bool { return e.Password == password }, at)
}

func (s *Service) touchMatching(uid string, match func(Entry) bool, at time.Time) error {
	key, err := s.readKey(uid)
	if errors.Is(err, ErrMissingKey) {
		return nil
	}
	if err != nil {
		return err
	}
	stamp := at.UTC().Format(time.RFC3339)
	return s.store.UpdateFile(uid, store.FileVault, func(old []byte, found bool) ([]byte, error) {
		if !found {
			return nil, nil
		}
		entries, err := decodeEntries(key, old, true)
		if err != nil {
			return nil, err
		}
		changed := false
		for i := range entries {
			if !match(entries[i]) {
				continue
			}
			entries[i].LastUsedAt = stamp
			entries[i].UseCount++
			changed = true
			break
		}
		if !changed {
			return old, nil
		}
		return encryptEntries(key, entries)
	})
}

// Recent 返回最近命中的条目，按 lastUsedAt 倒序，最多 limit 条。
func (s *Service) Recent(uid string, limit int) ([]Entry, error) {
	entries, err := s.List(uid)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 20
	}
	sort.SliceStable(entries, func(i, j int) bool {
		return parseTime(entries[i].LastUsedAt).After(parseTime(entries[j].LastUsedAt))
	})
	out := make([]Entry, 0, limit)
	for _, e := range entries {
		if e.LastUsedAt == "" {
			continue
		}
		out = append(out, e)
		if len(out) == limit {
			break
		}
	}
	return out, nil
}

func (s *Service) load(uid string) ([]Entry, error) {
	blob, found, err := s.store.Read(uid, store.FileVault)
	if err != nil {
		return nil, err
	}
	if !found {
		return []Entry{}, nil
	}
	key, err := s.readKey(uid)
	if err != nil {
		return nil, err
	}
	return decodeEntries(key, blob, true)
}

func (s *Service) readKey(uid string) ([]byte, error) {
	key, found, err := s.store.Read(uid, store.FileVaultKey)
	if err != nil {
		return nil, err
	}
	if !found {
		return nil, ErrMissingKey
	}
	if len(key) != keySize {
		return nil, ErrInvalidKey
	}
	return key, nil
}

func (s *Service) ensureKey(uid string) ([]byte, error) {
	if key, err := s.readKey(uid); err == nil {
		return key, nil
	} else if !errors.Is(err, ErrMissingKey) {
		return nil, err
	}

	// 已有密文却没有密钥时不得新造密钥，否则旧数据永久无法解密。
	if _, found, err := s.store.Read(uid, store.FileVault); err != nil {
		return nil, err
	} else if found {
		return nil, ErrMissingKey
	}

	s.keyMu.Lock()
	defer s.keyMu.Unlock()
	if key, err := s.readKey(uid); err == nil {
		return key, nil
	} else if !errors.Is(err, ErrMissingKey) {
		return nil, err
	}
	key := make([]byte, keySize)
	if _, err := rand.Read(key); err != nil {
		return nil, fmt.Errorf("vault: generate key: %w", err)
	}
	if err := s.store.Write(uid, store.FileVaultKey, key); err != nil {
		return nil, err
	}
	return key, nil
}

func autoName(entries []Entry) string {
	used := make(map[string]bool, len(entries))
	for i := range entries {
		used[entries[i].Name] = true
	}
	if !used["密码"] {
		return "密码"
	}
	for i := 2; ; i++ {
		name := fmt.Sprintf("密码 (%d)", i)
		if !used[name] {
			return name
		}
	}
}

func normalizeEntry(e *Entry) error {
	e.Name = strings.TrimSpace(e.Name)
	if utf8.RuneCountInString(e.Name) > MaxNameRunes {
		return &ValidationError{Message: fmt.Sprintf("名称最多 %d 个字符", MaxNameRunes)}
	}
	if len(e.Password) > MaxPasswordBytes {
		return &ValidationError{Message: fmt.Sprintf("密码最多 %d 字节", MaxPasswordBytes)}
	}
	tags := make([]string, 0, len(e.Tags))
	seen := make(map[string]bool, len(e.Tags))
	for _, tag := range e.Tags {
		tag = strings.TrimSpace(tag)
		if tag == "" || seen[tag] {
			continue
		}
		if utf8.RuneCountInString(tag) > MaxTagRunes {
			return &ValidationError{Message: fmt.Sprintf("分类最多 %d 个字符", MaxTagRunes)}
		}
		seen[tag] = true
		tags = append(tags, tag)
	}
	if len(tags) > MaxTags {
		return &ValidationError{Message: fmt.Sprintf("标签最多 %d 个", MaxTags)}
	}
	e.Tags = tags
	return nil
}

func newID() (string, error) {
	b := make([]byte, 16)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("vault: generate id: %w", err)
	}
	return hex.EncodeToString(b), nil
}

func nowUTC() string {
	return time.Now().UTC().Format(time.RFC3339)
}

func parseTime(v string) time.Time {
	t, err := time.Parse(time.RFC3339, v)
	if err != nil {
		return time.Time{}
	}
	return t
}

func cloneTags(in []string) []string {
	if len(in) == 0 {
		return []string{}
	}
	return append([]string(nil), in...)
}
