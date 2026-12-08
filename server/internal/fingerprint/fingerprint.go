// Package fingerprint 计算压缩包的内容指纹。
//
// 指纹是首卷字节数加上首 1 MiB 的 SHA-256（GLOSSARY.md「内容指纹」、
// SPEC §10.1）。编码记忆与密码绑定共用这个键，分卷按首卷计算。
package fingerprint

import (
	"crypto/sha256"
	"fmt"
	"io"
	"os"
)

const sampleSize = 1 << 20

// ContentFingerprint 返回 firstVolume 的内容指纹。
func ContentFingerprint(firstVolume string) (string, error) {
	f, err := os.Open(firstVolume)
	if err != nil {
		return "", fmt.Errorf("fingerprint: open: %w", err)
	}
	defer f.Close()

	st, err := f.Stat()
	if err != nil {
		return "", fmt.Errorf("fingerprint: stat: %w", err)
	}
	h := sha256.New()
	if _, err := io.CopyN(h, f, sampleSize); err != nil && err != io.EOF {
		return "", fmt.Errorf("fingerprint: read: %w", err)
	}
	return fmt.Sprintf("%d:%x", st.Size(), h.Sum(nil)), nil
}
