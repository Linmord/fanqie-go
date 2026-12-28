package appapi

import (
	"bytes"
	"compress/gzip"
	"io"
	"strings"

	"github.com/andybalholm/brotli"

	"fanqie-go/internal/fcutil"
)

// decodeRespBody 解压 gzip / brotli 响应体（若未压缩则原样返回）。
func decodeRespBody(res *fcutil.Resp) []byte {
	if res == nil {
		return nil
	}
	body := res.Body
	enc := ""
	if res.Header != nil {
		enc = strings.ToLower(strings.TrimSpace(res.Header.Get("Content-Encoding")))
	}
	if len(body) >= 2 && body[0] == 0x1f && body[1] == 0x8b {
		if zr, err := gzip.NewReader(bytes.NewReader(body)); err == nil {
			if out, err := io.ReadAll(zr); err == nil {
				_ = zr.Close()
				return out
			}
			_ = zr.Close()
		}
	}
	if strings.Contains(enc, "br") || strings.Contains(enc, "brotli") {
		if out, err := io.ReadAll(brotli.NewReader(bytes.NewReader(body))); err == nil {
			return out
		}
	}
	return body
}

func bodyLooksJSON(b []byte) bool {
	t := bytes.TrimSpace(b)
	return len(t) > 0 && (t[0] == '{' || t[0] == '[')
}
