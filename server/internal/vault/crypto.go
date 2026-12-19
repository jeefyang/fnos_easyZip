package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"encoding/json"
	"fmt"
)

const (
	keySize     = 32
	fileVersion = 1
)

// sealedFile 是 vault.json 的落盘形状：AES-256-GCM 密文与独立 nonce。
type sealedFile struct {
	Version int    `json:"version"`
	Nonce   string `json:"nonce"`
	Data    string `json:"data"`
}

type document struct {
	Entries []Entry `json:"entries"`
}

func decodeEntries(key, blob []byte, found bool) ([]Entry, error) {
	if !found {
		return []Entry{}, nil
	}
	var sf sealedFile
	if err := json.Unmarshal(blob, &sf); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if sf.Version != fileVersion {
		return nil, fmt.Errorf("%w: unsupported version %d", ErrCorrupt, sf.Version)
	}
	nonce, err := base64.StdEncoding.DecodeString(sf.Nonce)
	if err != nil {
		return nil, fmt.Errorf("%w: bad nonce", ErrDecrypt)
	}
	data, err := base64.StdEncoding.DecodeString(sf.Data)
	if err != nil {
		return nil, fmt.Errorf("%w: bad data", ErrDecrypt)
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("%w: bad nonce length", ErrDecrypt)
	}
	plain, err := gcm.Open(nil, nonce, data, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrDecrypt, err)
	}
	var doc document
	if err := json.Unmarshal(plain, &doc); err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCorrupt, err)
	}
	if doc.Entries == nil {
		doc.Entries = []Entry{}
	}
	for i := range doc.Entries {
		if doc.Entries[i].Tags == nil {
			doc.Entries[i].Tags = []string{}
		}
		if doc.Entries[i].UpdatedAt == "" {
			doc.Entries[i].UpdatedAt = doc.Entries[i].CreatedAt
		}
	}
	return doc.Entries, nil
}

func encryptEntries(key []byte, entries []Entry) ([]byte, error) {
	if entries == nil {
		entries = []Entry{}
	}
	plain, err := json.Marshal(document{Entries: entries})
	if err != nil {
		return nil, fmt.Errorf("vault: marshal entries: %w", err)
	}
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("vault: generate nonce: %w", err)
	}
	data := gcm.Seal(nil, nonce, plain, nil)
	blob, err := json.MarshalIndent(sealedFile{
		Version: fileVersion,
		Nonce:   base64.StdEncoding.EncodeToString(nonce),
		Data:    base64.StdEncoding.EncodeToString(data),
	}, "", "  ")
	if err != nil {
		return nil, fmt.Errorf("vault: marshal sealed file: %w", err)
	}
	return append(blob, '\n'), nil
}

func newGCM(key []byte) (cipher.AEAD, error) {
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("vault: cipher: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: gcm: %w", err)
	}
	return gcm, nil
}
