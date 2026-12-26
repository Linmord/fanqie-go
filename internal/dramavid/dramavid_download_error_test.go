package dramavid

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestIsTransientDownloadErrorTable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"nil", nil, false},
		{"retriable-wrap", retriableError{errors.New("x")}, true},
		{"http-403", errors.New("源站返回 HTTP 403"), true},
		{"http-429", errors.New("源站返回 HTTP 429"), true},
		{"http-500", errors.New("源站返回 HTTP 502"), true},
		{"http-400", errors.New("源站返回 HTTP 400"), false},
		{"http-404", errors.New("源站返回 HTTP 404"), false},
		{"bad-url", errors.New("下载地址不合法: parse"), false},
		{"bad-scheme", errors.New("下载地址协议不对：http"), false},
		{"bad-redirect", errors.New("重定向地址无效"), false},
		{"too-many-redirects", errors.New("下载地址重定向次数过多"), false},
		{"wrong-content-type", errors.New("下载到的不是视频（Content-Type: text/html）"), false},
		{"not-mp4-head", errors.New("下载到的不是 mp4（文件头缺少 ftyp），多半是 CDN 回的错误页"), false},
		{"too-small", errors.New("下载到的片源只有 1024 字节，判为失败"), false},
		{"network-timeout", errors.New("连接 CDN 失败: i/o timeout"), true},
		{"tls-handshake", errors.New("CDN TLS 握手失败: EOF"), true},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := isTransientDownloadError(tc.err); got != tc.want {
				t.Fatalf("isTransientDownloadError(%v) = %v, want %v", tc.err, got, tc.want)
			}
		})
	}
}

func TestDownloadOnceBytesClassifiesPermanentAndTransient(t *testing.T) {
	mux := http.NewServeMux()
	mux.HandleFunc("/404", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusNotFound) })
	mux.HandleFunc("/400", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusBadRequest) })
	mux.HandleFunc("/html", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte("<html>error page</html>"))
	})
	mux.HandleFunc("/html-as-video", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(strings.Repeat("<html>error page</html>", 7000)))
	})
	mux.HandleFunc("/small-video", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/mp4")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'})
	})
	mux.HandleFunc("/429", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusTooManyRequests) })
	mux.HandleFunc("/500", func(w http.ResponseWriter, r *http.Request) { w.WriteHeader(http.StatusInternalServerError) })
	srv := httptest.NewServer(mux)
	defer srv.Close()

	cases := []struct {
		name          string
		url           string
		wantRetriable bool
		wantErrPart   string
	}{
		{"404", srv.URL + "/404", false, "HTTP 404"},
		{"400", srv.URL + "/400", false, "HTTP 400"},
		{"wrong-content-type", srv.URL + "/html", false, "Content-Type"},
		{"html-as-video-bad-head", srv.URL + "/html-as-video", false, "不是 mp4"},
		{"small-fake-ftyp", srv.URL + "/small-video", false, "只有 12 字节"},
		{"bad-url", "://bad", false, "下载地址"},
		{"429", srv.URL + "/429", true, "HTTP 429"},
		{"500", srv.URL + "/500", true, "HTTP 500"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			out := filepath.Join(t.TempDir(), "out.mp4")
			err := downloadWithProgressBytesOnce(tc.url, out, nil)
			if err == nil {
				t.Fatal("应返回错误")
			}
			if got := IsRetriableError(err); got != tc.wantRetriable {
				t.Fatalf("IsRetriableError(%v) = %v，想要 %v", err, got, tc.wantRetriable)
			}
			if !strings.Contains(err.Error(), tc.wantErrPart) {
				t.Fatalf("错误 %q 缺少 %q", err.Error(), tc.wantErrPart)
			}
		})
	}
}

func TestDownloadWithUTLS200InvalidContentIsPermanent(t *testing.T) {
	oldFetch := fetchDramaSourceToFile
	t.Cleanup(func() { fetchDramaSourceToFile = oldFetch })

	cases := []struct {
		name     string
		data     []byte
		wantPart string
	}{
		{"html-200", []byte(strings.Repeat("<html>error page</html>", 7000)), "不是 mp4"},
		{"small-fake-ftyp", []byte{0, 0, 0, 12, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm'}, "只有 12 字节"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			fetchDramaSourceToFile = func(rawURL, path string, onProgress func(loaded, total int64)) error {
				if err := os.WriteFile(path, tc.data, 0o644); err != nil {
					return err
				}
				if onProgress != nil {
					onProgress(int64(len(tc.data)), int64(len(tc.data)))
				}
				return nil
			}
			out := filepath.Join(t.TempDir(), "out.mp4")
			err := downloadWithUTLS("https://cdn.example/bad.mp4", out, nil)
			if err == nil {
				t.Fatal("HTTPS 200 返回非法内容应报错")
			}
			if !strings.Contains(err.Error(), tc.wantPart) {
				t.Fatalf("错误 %q 缺少 %q", err.Error(), tc.wantPart)
			}
			if IsRetriableError(err) {
				t.Fatalf("HTTPS 200 返回非法内容不应是 retriableError: %v", err)
			}
			if !isPermanentDownloadError(err) {
				t.Fatalf("应判为永久错误: %v", err)
			}
			// 与 HTTP 路径同样的永久错误合并后仍不可重试。
			if IsRetriableError(combineDownloadErrors(err, err)) {
				t.Fatalf("两路都是永久内容错误时不应可重试: %v", err)
			}
		})
	}
}

func TestCombineDownloadErrorsPermanentWins(t *testing.T) {
	transientUTLS := []error{
		errors.New("源站返回 HTTP 503"),
		errors.New("CDN TLS 握手失败: EOF"),
		retriableError{errors.New("连接 CDN 失败: timeout")},
	}
	permanentHTTP := []error{
		errors.New("下载片源失败: HTTP 404"),
		errors.New("下载到的不是视频（Content-Type: text/html）"),
		errors.New("下载到的不是 mp4（文件头缺少 ftyp）"),
		errors.New("下载到的片源只有 12 字节，判为失败"),
	}
	for _, uerr := range transientUTLS {
		for _, herr := range permanentHTTP {
			err := combineDownloadErrors(uerr, herr)
			if IsRetriableError(err) {
				t.Fatalf("uTLS 可重试 + HTTP 永久 不应可重试: utls=%v http=%v", uerr, herr)
			}
			if !isPermanentDownloadError(herr) {
				t.Fatalf("HTTP 错误应判永久: %v", herr)
			}
		}
	}
	// 对称：uTLS 永久 + HTTP 可重试也不应重试。
	if err := combineDownloadErrors(
		errors.New("源站返回 HTTP 404"),
		retriableError{errors.New("下载片源失败: HTTP 500")},
	); IsRetriableError(err) {
		t.Fatalf("uTLS 永久 + HTTP 可重试不应可重试: %v", err)
	}
	// 两路都瞬态时保留重试。
	if err := combineDownloadErrors(
		errors.New("源站返回 HTTP 429"),
		retriableError{errors.New("下载片源失败: HTTP 503")},
	); !IsRetriableError(err) {
		t.Fatalf("两路瞬态应保留可重试: %v", err)
	}
}
