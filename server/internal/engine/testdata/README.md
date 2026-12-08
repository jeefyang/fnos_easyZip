# engine testdata

These fixtures are checked in so the engine tests run without building archives at test time.
All are tiny; none contain user data.

| file | purpose | notes |
| --- | --- | --- |
| `t.tgz`, `t.tbz`, `t.txz` | two-stage tar handling | outer compression + inner tar, one `a.txt` containing `hello\n` |
| `t.tar.zst` | bsdtar one-step path | same payload |
| `plain.zip`, `plain.7z` | unencrypted list/extract | one `plain.txt` |
| `enc_known.zip` | AES-256 ZIP, password `password` | one `secret.txt` |
| `enc_known.7z` | header-encrypted 7z, password `password` | list without password must report PASSWORD_REQUIRED |
| `enc2.7z` | encrypted 7z used for wrong-password classification | password is `password`; tests pass `wrong` |
| `rar5.rar` | RAR5 unencrypted | libarchive test file; `helloworld.txt` = `hello libarchive test suite!\n` |
| `comp.rar` | RAR5 stored data | one 1200-byte `test.bin` (content not asserted) |
| `split.7z.001`..`004` | 7z multi-volume | first volume opens the set; `big.bin` is 3000 bytes |
| `multi.z01`, `multi.zip` | split ZIP (`.z01` entry + last `.zip`) | generated fixture: disk-relative local-header offsets and per-disk numbers; 7-Zip 25 lists and extracts it |
| `zipvol.zip.001`..`004` | numeric split ZIP (`name.zip.001`) | generated with 7-Zip `a -tzip -mx=0 -v2k`; one 6000-byte `rnd.bin` |
| `gbk.zip` | non-UTF-8 filename | original GBK bytes; kept for the encoding/fixup work in T7 |
| `rar3-old.rar`, `rar3-old.r00`, `rar3-old.r01` | RAR4 old-style volumes (`.rar` + `.r00`) | `vols/bigfile.txt` 205000 B, `vols/smallfile.txt` 2050 B; from [markokr/rarfile](https://github.com/markokr/rarfile) test files, ISC |
| `rar3-vols.part1.rar`..`part3.rar` | RAR4 `partN.rar` volumes | same two entries; from [markokr/rarfile](https://github.com/markokr/rarfile) test files, ISC |
| `rar5-hpsw.rar` | RAR5 header-encrypted, password `password` | list without password must report PASSWORD_REQUIRED; `stest1.txt`/`stest2.txt` are 2048 B each |
| `rar3-comment-psw.rar` | RAR4 data-encrypted, password `password` | headers stay readable; wrong password must surface as PASSWORD_WRONG; both entries are empty |

`rar5.rar` and `comp.rar` come from the libarchive test suite (BSD-2-Clause). The `rar3-*` and `rar5-hpsw.rar` fixtures come from markokr/rarfile (ISC). Passwords are deliberately trivial because these files are test-only.

Regenerate split ZIP with `.scratch/tmp/zgen/mkz01d.py` (relative-offset variant). Its central
directory must put the disk number in the *disk-start* field and use offsets relative to that disk;
absolute offsets make 7-Zip report `Headers Error` even though it can still list the archive.
