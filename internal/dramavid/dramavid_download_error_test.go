package dramavid

import (
	"errors"
	"net/http"
	"net/http/httptest"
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
