package engine

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/crypto/openpgp"
	"golang.org/x/crypto/openpgp/armor"

	"easyzip/internal/apperr"
)

// gpgEngine 解密口令加密的 OpenPGP 文件（.gpg/.pgp/.asc）。解密后的内容
// 若仍是可识别的压缩包，就在同一个任务里继续交给 Manager 解压；否则作为
// 单个文件落到目标目录。只支持口令（对称）加密，公钥加密需要私钥，首版不做。
type gpgEngine struct{ m *Manager }

func (g *gpgEngine) Kind() Kind { return KindGPG }

var errGPGPrivateKey = errors.New("gpg: public-key encrypted")

func (g *gpgEngine) List(ctx context.Context, req ListRequest) (ListResult, error) {
	path, inner, err := g.decrypt(ctx, req.Archive, req.Password, "")
	if err != nil {
		return ListResult{}, err
	}
	defer os.Remove(path)
	if f := archiveFormat(inner); f != "" && f != "gpg" {
		return g.m.List(ctx, ListRequest{Archive: path, Password: req.Password})
	}
	name := inner
	return ListResult{
		Entries:  []Entry{{Name: name, NameRaw: []byte(name)}},
		Encoding: "utf-8",
	}, nil
}

func (g *gpgEngine) Test(ctx context.Context, req TestRequest) error {
	path, inner, err := g.decrypt(ctx, req.Archive, req.Password, "")
	if err != nil {
		return err
	}
	defer os.Remove(path)
	if f := archiveFormat(inner); f != "" && f != "gpg" {
		return g.m.Test(ctx, TestRequest{Archive: path, Password: req.Password})
	}
	return nil
}

func (g *gpgEngine) Extract(ctx context.Context, req ExtractRequest, onProgress func(Progress)) error {
	path, inner, err := g.decrypt(ctx, req.Archive, req.Password, req.Dest)
	if err != nil {
		return err
	}
	defer os.Remove(path)
	if f := archiveFormat(inner); f != "" && f != "gpg" {
		return g.m.Extract(ctx, ExtractRequest{
			Archive:   path,
			Dest:      req.Dest,
			Password:  req.Password,
			Encrypted: req.Encrypted,
		}, onProgress)
	}
	final := uniquePath(filepath.Join(req.Dest, inner))
	if err := os.Rename(path, final); err != nil {
		return apperrDestNotWritable()
	}
	if onProgress != nil {
		onProgress(Progress{Percent: 100})
	}
	return nil
}

func (g *gpgEngine) Compress(context.Context, CompressRequest, func(Progress)) error {
	return apperr.New(apperr.CodeUnsupportedFormat, "GPG 只支持解密，不支持压缩", "选择其它压缩格式")
}

// decrypt 解密到临时文件，返回临时文件路径与去掉 .gpg 后缀的内层文件名。
// dir 为空时优先用源目录，失败再退回系统临时目录；Extract 传目标目录，
// 保证后续 rename 不跨设备。
func (g *gpgEngine) decrypt(ctx context.Context, archive, password, dir string) (string, string, error) {
	inner := gpgInnerName(archive)
	suffix := ""
	if f := archiveFormat(inner); f != "" && f != "gpg" {
		suffix = "." + f
	}
	if dir == "" {
		dir = filepath.Dir(archive)
	}
	out, err := os.CreateTemp(dir, ".easyzip-gpg-*"+suffix)
	if err != nil {
		// 源目录只读时退回系统临时目录。
		dir = os.TempDir()
		out, err = os.CreateTemp(dir, ".easyzip-gpg-*"+suffix)
	}
	if err != nil {
		return "", "", apperrDestNotWritable()
	}
	path := out.Name()
	cleanup := func() {
		_ = out.Close()
		_ = os.Remove(path)
	}

	src, err := os.Open(archive)
	if err != nil {
		cleanup()
		return "", "", apperr.NotFound()
	}
	defer src.Close()
	br := bufio.NewReaderSize(src, 64*1024)
	body := io.Reader(br)
	if head, _ := br.Peek(64); bytes.Contains(head, []byte("-----BEGIN PGP")) {
		block, aerr := armor.Decode(br)
		if aerr != nil {
			cleanup()
			return "", "", apperrCorrupt()
		}
		body = block.Body
	}

	needPassword := false
	needPrivateKey := false
	prompted := false
	md, err := openpgp.ReadMessage(body, nil, func(_ []openpgp.Key, symmetric bool) ([]byte, error) {
		if !symmetric {
			needPrivateKey = true
			return nil, errGPGPrivateKey
		}
		if password == "" {
			needPassword = true
			return nil, errors.New("gpg: password required")
		}
		// openpgp 在口令错误时会再次调用 prompt 换一个候选；同一个密码
		// 不重复给，避免拒绝后无限循环。
		if prompted {
			return nil, errors.New("gpg: password rejected")
		}
		prompted = true
		return []byte(password), nil
	}, nil)
	if err != nil {
		cleanup()
		return "", "", gpgError(err, password, needPassword, needPrivateKey)
	}
	if _, err := copyWithContext(ctx, out, md.UnverifiedBody); err != nil {
		cleanup()
		if ctx.Err() != nil {
			return "", "", apperrCancelled()
		}
		return "", "", gpgError(err, password, needPassword, needPrivateKey)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(path)
		return "", "", apperrDestNotWritable()
	}
	return path, inner, nil
}

func gpgInnerName(archive string) string {
	base := filepath.Base(archive)
	lower := strings.ToLower(base)
	for _, ext := range []string{".gpg", ".pgp", ".asc"} {
		if strings.HasSuffix(lower, ext) {
			if name := base[:len(base)-len(ext)]; name != "" {
				return name
			}
			break
		}
	}
	return base + ".out"
}

func gpgError(err error, password string, needPassword, needPrivateKey bool) error {
	if needPrivateKey {
		return apperr.New(apperr.CodePasswordRequired, "该 GPG 文件使用公钥加密", "首版只支持口令加密的 GPG 文件")
	}
	if needPassword {
		return apperr.New(apperr.CodePasswordRequired, "需要 GPG 密码", "输入该文件的 GPG 密码")
	}
	if password != "" {
		return withDetail(apperr.New(apperr.CodePasswordWrong, "GPG 密码不正确", "换一个密码后重试"), err.Error())
	}
	return withDetail(apperrCorrupt(), err.Error())
}
