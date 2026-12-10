package engine

import "unicode/utf8"

// sevenZipName 把 7zz -sccUTF-8 输出里的文件名还原为归档中的原始字节。
//
// Linux 版 7-Zip 无法按代码页转码：可解释的字节按 UTF-8 输出，无法解释的
// 原始字节既可能映射到 U+EF00..U+EFFF（byte = rune - 0xEF00，见
// docs/research/2026-12-08-filename-encoding.md:112-123），也可能原样透传。
// 因此按字节扫描：合法 UTF-8 序列照抄，非法单字节原样保留，不能按 rune
// 迭代——Go 会把非法字节换成 U+FFFD，丢掉 GBK/Big5 等文件名。
func sevenZipName(s string) []byte {
	out := make([]byte, 0, len(s))
	for i := 0; i < len(s); {
		r, size := utf8.DecodeRuneInString(s[i:])
		if r == utf8.RuneError && size == 1 {
			out = append(out, s[i])
			i++
			continue
		}
		if r >= 0xEF00 && r <= 0xEFFF {
			out = append(out, byte(r-0xEF00))
		} else {
			out = append(out, s[i:i+size]...)
		}
		i += size
	}
	return out
}
