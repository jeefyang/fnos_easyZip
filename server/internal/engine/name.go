package engine

// sevenZipName 把 7zz -sccUTF-8 输出里的文件名还原为归档中的原始字节。
//
// Linux 版 7-Zip 无法按代码页转码，会把无法解释的原始字节映射到
// U+EF00..U+EFFF（byte = rune - 0xEF00），其余字符按 UTF-8 输出。
// docs/research/2026-12-08-filename-encoding.md:112-123 有源码实证。
func sevenZipName(s string) []byte {
	out := make([]byte, 0, len(s))
	for _, r := range s {
		if r >= 0xEF00 && r <= 0xEFFF {
			out = append(out, byte(r-0xEF00))
			continue
		}
		out = append(out, string(r)...)
	}
	return out
}
