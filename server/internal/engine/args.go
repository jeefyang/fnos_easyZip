package engine

import (
	"path/filepath"
	"strconv"
	"strings"
)

// 参数构造全部是纯函数，便于单测固定“密码不进 argv”的契约。
//
// 7-Zip 26.06 的语义（UI/Console/Main.cpp:1356 与 OpenCallbackConsole.cpp:87）：
// 解压/列表/测试时 PasswordIsDefined = options.PasswordEnabled，裸 -p 会把密码
// 标成“已定义的空串”，于是不再提示、也不读 stdin，加密包直接报 Wrong password。
// 所以解压侧一律不传 -p，只在需要时由 7zz 提示并从 stdin 读密码。
// 压缩侧相反：Main.cpp:1587 的 AskPassword = PasswordEnabled && Password.IsEmpty()，
// 裸 -p 恰好触发提示并读 stdin，因此压缩保留裸 -p。两种情况下密码都不进 argv。

func sevenZipListArgs(archive string) []string {
	return []string{"l", "-slt", "-sccUTF-8", "-bsp0", archive}
}

// 压缩后完整性校验与解压共用进度解析：-bsp1 让 7zz 输出百分比，
// 任务层据此刷新 LastProgressAt，长时间校验不会误判停滞（SPEC §7.3）。
// -bso0 继续屏蔽普通消息，避免包内文件名混进错误归因。
func sevenZipTestArgs(archive string, entries []string) []string {
	args := []string{"t", "-bso0", "-bsp1", archive}
	return withEntries(args, entries)
}

func sevenZipExtractArgs(req ExtractRequest) []string {
	args := []string{"x", "-o" + req.Dest, "-y", "-aou", "-mmt=on", "-bsp1", "-bb1", req.Archive}
	return withEntries(args, req.Entries)
}

// withEntries 在条目名前插入 --，避免归档内以 - 开头的文件名被引擎当作开关。
func withEntries(args, entries []string) []string {
	if len(entries) == 0 {
		return args
	}
	return append(append(args, "--"), entries...)
}

func sevenZipCompressArgs(req CompressRequest) ([]string, error) {
	format := normalizeFormat(req.Format)
	t, ok := sevenZipType(format)
	if !ok {
		return nil, apperrUnsupported()
	}
	level := req.Level
	if level < 0 || level > 9 {
		level = 5
	}
	args := []string{"a", "-t" + t, "-mx=" + strconv.Itoa(level), "-bsp1", "-bb1"}
	if format == "7z" || format == "zip" {
		args = append(args, "-mmt=on")
	}
	// 分卷只有 7z 与 zip；其它格式即便传了也忽略（SPEC §7.1）。
	if req.SplitSize != "" && (format == "7z" || format == "zip") {
		args = append(args, "-v"+req.SplitSize)
	}
	if req.Password != "" && (format == "7z" || format == "zip") {
		// 裸 -p 触发提示并从 stdin 读密码，密码不进 argv（ADR-0007）。
		args = appendPasswordFlag(args, req.Password)
		if format == "zip" {
			// zip 默认 ZipCrypto；SPEC §7.1 要求 AES-128/256，取 AES-256。
			args = append(args, "-mem=AES256")
		}
	}
	// 文件名加密 -mhe 首版不提供（SPEC §7.1），不传该开关。
	// 7z 的 Deflate 参数映射到 LZMA2；zip 的 LZMA2 映射到 Deflate（SPEC §7.1）。
	if format == "7z" {
		method, err := sevenZipMethod(req.Method)
		if err != nil {
			return nil, err
		}
		if method != "" {
			args = append(args, "-m0="+method)
		}
		if req.Solid != nil {
			if *req.Solid {
				args = append(args, "-ms=on")
			} else {
				args = append(args, "-ms=off")
			}
		}
		if strings.TrimSpace(req.Dictionary) != "" {
			args = append(args, "-md="+strings.TrimSpace(req.Dictionary))
		}
	}
	if format == "zip" {
		method, err := zipMethod(req.Method)
		if err != nil {
			return nil, err
		}
		if method != "" {
			args = append(args, "-mm="+method)
		}
	}
	args = append(args, req.Dest)
	return append(args, req.Sources...), nil
}

// sevenZipMethod 按 SPEC §7.1 映射 7z 方法：Deflate 落到 LZMA2；
// 空值表示使用引擎默认。
func sevenZipMethod(method string) (string, error) {
	m := strings.ToLower(strings.TrimSpace(method))
	switch m {
	case "":
		return "", nil
	case "lzma2", "deflate":
		return "lzma2", nil
	default:
		return "", apperrUnsupported()
	}
}

// zipMethod 按 SPEC §7.1 映射 zip 方法：LZMA2 落到 Deflate；
// 空值表示使用引擎默认（同样是 Deflate）。
func zipMethod(method string) (string, error) {
	switch strings.ToLower(strings.TrimSpace(method)) {
	case "":
		return "", nil
	case "lzma2", "deflate":
		return "Deflate", nil
	default:
		return "", apperrUnsupported()
	}
}

func sevenZipType(format string) (string, bool) {
	switch format {
	case "7z":
		return "7z", true
	case "zip":
		return "zip", true
	case "tar":
		return "tar", true
	case "gz":
		return "gzip", true
	case "bz2":
		return "bzip2", true
	case "xz":
		return "xz", true
	case "zst":
		return "zstd", true
	}
	return "", false
}

// unrar 同样不传 -p：加密包由 unrar 自己提示，密码从 stdin 读。
// 传裸 -p 在不同 unrar 版本上可能被当成空密码，重演 7zz 的问题。
//
// 列表模式不能加 -idq：consio.cpp 的 mprintf 在 MSG_ERRONLY 下直接 return，
// `lb -idq` 会完全没有输出。列表名还受 locale 影响（Unix 走 fputws），
// cleanEnv 固定 LANG=C 时非 ASCII 名可能降级；因此 RAR 列表始终优先 7zz
// （-sccUTF-8 + 私用区还原原始字节），`unrar lb` 只作 7zz 缺失时的兜底。
// 解压落盘名不受影响：unrar 的 WideToCharMap 会把私用区字符还原成原始字节。
func unrarListArgs(archive string) []string {
	return []string{"lb", archive}
}

// -idq 只把普通消息压到“仅错误”，不会屏蔽 unrar 的密码问答：
// consio.cpp 的 GetConsolePassword 仍向 stderr 打提示并从重定向的 stdin 读一行。
func unrarTestArgs(archive string, entries []string) []string {
	args := []string{"t", "-idq", archive}
	return withEntries(args, entries)
}

func unrarExtractArgs(req ExtractRequest) []string {
	args := []string{"x", "-y", "-o+", "-idq", req.Archive}
	args = withEntries(args, req.Entries)
	// unrar 的目标目录必须带尾分隔符，否则会被当成条目名。
	dest := req.Dest
	if !strings.HasSuffix(dest, string(filepath.Separator)) && !strings.HasSuffix(dest, "/") {
		dest += string(filepath.Separator)
	}
	return append(args, dest)
}

func bsdtarListArgs(archive string) []string {
	return []string{"-t", "-f", archive}
}

func bsdtarTestArgs(archive string) []string {
	return []string{"-x", "-f", archive, "-O", "--no-same-owner"}
}

func bsdtarExtractArgs(req ExtractRequest) []string {
	args := []string{"-x", "-f", req.Archive, "-C", req.Dest, "--no-same-owner", "--no-same-permissions"}
	return withEntries(args, req.Entries)
}

func bsdtarCompressArgs(req CompressRequest) ([]string, error) {
	format := normalizeFormat(req.Format)
	args := []string{"-c", "-f", req.Dest}
	switch format {
	case "tar":
		args = append(args, "--format=pax")
	case "tar.gz":
		args = append(args, "-z")
	case "tar.bz2":
		args = append(args, "-j")
	case "tar.xz":
		args = append(args, "-J")
	case "tar.zst":
		args = append(args, "--zstd")
	case "tar.lz4":
		args = append(args, "--lz4")
	default:
		return nil, apperrUnsupported()
	}
	dir := req.WorkDir
	if dir == "" {
		// 来源是绝对路径时，bsdtar 会把归档名写成去掉前导 / 的完整路径。
		// 逐个用 -C 父目录 + 基名，保证包里只有用户选中的目录名本身。
		for _, source := range req.Sources {
			if filepath.IsAbs(source) {
				args = append(args, "-C", filepath.Dir(source), filepath.Base(source))
			} else {
				args = append(args, source)
			}
		}
		return args, nil
	}
	args = append(args, "-C", dir)
	return append(args, req.Sources...), nil
}

func appendPasswordFlag(args []string, password string) []string {
	if password != "" {
		return append(args, "-p")
	}
	return args
}
