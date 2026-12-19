package dramavid

import (
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"os"
)

// validMP4File 纯 Go 检查顶层盒子是否完整，避免把错误页、截断文件或旧占位文件当成品。
func validMP4File(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || st.IsDir() || st.Size() < 16 {
		return false
	}
	size := st.Size()
	var head [16]byte
	sawFtyp, sawMoov, sawMdat := false, false, false
	for at := int64(0); at < size; {
		n := int64(len(head))
		if rest := size - at; rest < n {
			n = rest
		}
		if _, err := f.ReadAt(head[:n], at); err != nil && err != io.EOF {
			return false
		}
		kind, hdr, boxSize, err := cencHeader(head[:n], 0, uint64(size-at))
		if err != nil || hdr == 0 || boxSize < hdr {
			return false
		}
		if at == 0 && kind != [4]byte{'f', 't', 'y', 'p'} {
			return false
		}
		switch kind {
		case [4]byte{'f', 't', 'y', 'p'}:
			sawFtyp = true
		case [4]byte{'m', 'o', 'o', 'v'}:
			sawMoov = true
		case [4]byte{'m', 'd', 'a', 't'}:
			sawMdat = true
		}
		at += int64(boxSize)
	}
	return sawFtyp && sawMoov && sawMdat
}

// DirectPlayable 判断解密后的视频轨能否直接交给 WebView 播放。
func (p *CENCPlan) DirectPlayable() bool {
	if p == nil {
		return false
	}
	switch p.VideoCodec() {
	case "hvc1", "hev1", "avc1", "avc3":
		return true
	}
	return false
}

func decodeKeyHex(value string) ([]byte, error) {
	key, err := hex.DecodeString(value)
	if err != nil {
		return nil, fmt.Errorf("解密密钥不是十六进制: %w", err)
	}
	if len(key) != 16 {
		return nil, fmt.Errorf("解密密钥长度不对：%d", len(key))
	}
	return key, nil
}

func readCENCPlanFile(path string) (*CENCPlan, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil {
		return nil, err
	}
	size := st.Size()
	if size <= 0 {
		return nil, errors.New("MP4 文件为空")
	}
	var head [16]byte
	for at := int64(0); at < size; {
		n := int64(len(head))
		if rest := size - at; rest < n {
			n = rest
		}
		if _, err := f.ReadAt(head[:n], at); err != nil && err != io.EOF {
			return nil, err
		}
		kind, hdr, boxSize, err := cencHeader(head[:n], 0, uint64(size-at))
		if err != nil {
			return nil, err
		}
		if kind == [4]byte{'m', 'o', 'o', 'v'} {
			if boxSize > 64<<20 {
				return nil, fmt.Errorf("moov 过大：%d 字节", boxSize)
			}
			buf := make([]byte, int(boxSize))
			if _, err := f.ReadAt(buf, at); err != nil {
				return nil, err
			}
			return ParseCENCPlan(buf, uint64(at))
		}
		if hdr == 0 || boxSize < hdr {
			return nil, errors.New("MP4 盒子长度无效")
		}
		at += int64(boxSize)
	}
	return nil, errors.New("MP4 缺少 moov")
}

func copyProgressFile(src, dst string, total int64, progress func(percent int, written, total int64)) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(dst)
		}
	}()
	if total <= 0 {
		if st, err := in.Stat(); err == nil {
			total = st.Size()
		}
	}
	buf := make([]byte, 1<<20)
	var written int64
	lastPct := -1
	for {
		n, rerr := in.Read(buf)
		if n > 0 {
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			written += int64(n)
			if progress != nil {
				pct := 0
				if total > 0 {
					pct = int(written * 100 / total)
				}
				if pct > 100 {
					pct = 100
				}
				if pct != lastPct {
					lastPct = pct
					progress(pct, written, total)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	if progress != nil {
		progress(100, written, total)
	}
	return nil
}

func decryptDirectFile(in io.ReaderAt, total int64, dst string, key []byte, plan *CENCPlan, progress func(percent int, written, total int64)) error {
	if total <= 0 {
		return errors.New("密文文件为空")
	}
	if !plan.Encrypted() {
		return errors.New("没有可解密的样本")
	}
	out, err := os.OpenFile(dst, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0o644)
	if err != nil {
		return err
	}
	ok := false
	defer func() {
		_ = out.Close()
		if !ok {
			_ = os.Remove(dst)
		}
	}()
	buf := make([]byte, 4<<20)
	var offset int64
	lastPct := -1
	for offset < total {
		want := int64(len(buf))
		if rest := total - offset; rest < want {
			want = rest
		}
		n, rerr := in.ReadAt(buf[:want], offset)
		if n > 0 {
			if err := plan.Apply(key, uint64(offset), buf[:n]); err != nil {
				return err
			}
			if _, err := out.Write(buf[:n]); err != nil {
				return err
			}
			offset += int64(n)
			if progress != nil {
				pct := int(offset * 100 / total)
				if pct > 100 {
					pct = 100
				}
				if pct != lastPct {
					lastPct = pct
					progress(pct, offset, total)
				}
			}
		}
		if rerr == io.EOF {
			break
		}
		if rerr != nil {
			return rerr
		}
	}
	if offset != total {
		return fmt.Errorf("密文只读取了 %d/%d 字节", offset, total)
	}
	if err := out.Close(); err != nil {
		return err
	}
	ok = true
	if progress != nil {
		progress(100, total, total)
	}
	return nil
}
