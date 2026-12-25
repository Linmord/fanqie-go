package main

import (
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"fanqie-go/internal/webapi"
)

func TestDramaHTTPAuthMatrix(t *testing.T) {
	fix := buildRemuxHTTPFixture()
	upstream := serveRemuxFixture(t, fix.data, nil)
	videoID := "7000000000000000101"
	g := &gateway{
		token: "secret-token",
		remuxSource: func(vid, quality string, hevcNative bool) (webapi.DramaSource, error) {
			return webapi.DramaSource{
				VideoID: vid, Quality: quality, URL: upstream.URL + "/" + t.Name() + ".mp4",
				Direct: true, Codec: "h264",
			}, nil
		},
	}
	handler := g.handleDramaRemux()

	makeReq := func(query string, mutate func(*http.Request)) *http.Request {
		r := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/init"+query, nil)
		r.Host = "127.0.0.1:8787"
		if mutate != nil {
			mutate(r)
		}
		return r
	}
	do := func(query string, mutate func(*http.Request)) *httptest.ResponseRecorder {
		rec := httptest.NewRecorder()
		handler(rec, makeReq(query, mutate))
		return rec
	}

	cases := []struct {
		name   string
		query  string
		mutate func(*http.Request)
		want   int
	}{
		{
			name:   "cross-site sec-fetch-site is always 403",
			query:  "",
			mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") },
			want:   http.StatusForbidden,
		},
		{
			name:  "cross-site sec-fetch-site even with valid token is 403",
			query: "?token=secret-token",
			mutate: func(r *http.Request) {
				r.Header.Set("Sec-Fetch-Site", "cross-site")
			},
			want: http.StatusForbidden,
		},
		{
			name:  "cross-origin Origin is 403",
			query: "",
			mutate: func(r *http.Request) {
				r.Header.Set("Origin", "http://evil.example:8787")
			},
			want: http.StatusForbidden,
		},
		{
			name:  "cross-origin Origin even with valid token is 403",
			query: "?token=secret-token",
			mutate: func(r *http.Request) {
				r.Header.Set("Origin", "http://127.0.0.1:9999")
			},
			want: http.StatusForbidden,
		},
		{
			name:   "same-origin Origin allowed without token",
			query:  "",
			mutate: func(r *http.Request) { r.Header.Set("Origin", "http://127.0.0.1:8787") },
			want:   http.StatusOK,
		},
		{
			name:   "same-origin Sec-Fetch-Site allowed (video/media request)",
			query:  "",
			mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-origin") },
			want:   http.StatusOK,
		},
		{
			name:   "top-level navigation none allowed",
			query:  "",
			mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "none") },
			want:   http.StatusOK,
		},
		{
			name:   "local tool bare request allowed",
			query:  "",
			mutate: nil,
			want:   http.StatusOK,
		},
		{
			name:   "same-site without token denied",
			query:  "",
			mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
			want:   http.StatusForbidden,
		},
		{
			name:   "same-site with valid query token allowed",
			query:  "?token=secret-token",
			mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
			want:   http.StatusOK,
		},
		{
			name:   "valid query token from local tool allowed",
			query:  "?token=secret-token",
			mutate: nil,
			want:   http.StatusOK,
		},
		{
			name:   "valid header token allowed",
			query:  "",
			mutate: func(r *http.Request) { r.Header.Set(fanqieTokenHeader, "secret-token") },
			want:   http.StatusOK,
		},
		{
			name:   "wrong token is rejected when browser same-site",
			query:  "?token=wrong",
			mutate: func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "same-site") },
			want:   http.StatusForbidden,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			rec := do(tc.query, tc.mutate)
			if rec.Code != tc.want {
				t.Fatalf("status=%d，想要 %d，body=%s", rec.Code, tc.want, rec.Body.String())
			}
		})
	}

	// 其余短剧媒体/缓存/进度接口也必须先过同源/跨站拦截。
	otherHandlers := map[string]http.HandlerFunc{
		"/drama-stream/":  g.handleDramaStream(),
		"/drama-source/":  g.handleDramaSource(),
		"/drama-cache/":   g.handleDramaCacheUpload(),
		"/drama-progress": g.handleDramaProgress(),
	}
	for path, h := range otherHandlers {
		req := httptest.NewRequest(http.MethodPost, path+"7000000000000000101", nil)
		req.Host = "127.0.0.1:8787"
		req.Header.Set("Sec-Fetch-Site", "cross-site")
		rec := httptest.NewRecorder()
		h(rec, req)
		if rec.Code != http.StatusForbidden {
			t.Errorf("%s 跨站请求 status=%d，想要 403", path, rec.Code)
		}
	}
}

func TestDramaRemux502DoesNotLeakSignedURL(t *testing.T) {
	const signedURL = "https://cdn.example.com/path/secret.mp4?sign=TOPSECRET&exp=9999999999"
	g := &gateway{
		token: "secret-token",
		remuxSource: func(vid, quality string, hevcNative bool) (webapi.DramaSource, error) {
			return webapi.DramaSource{}, errors.New("拉取上游失败 " + signedURL + " 403 forbidden")
		},
	}
	videoID := "7000000000000000102"
	handler := g.handleDramaRemux()

	// init 502：固定文案，不回显 err / URL / 签名 query。
	initReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/init?q=720p&token=secret-token", nil)
	initRec := httptest.NewRecorder()
	handler(initRec, initReq)
	if initRec.Code != http.StatusBadGateway {
		t.Fatalf("init 上游失败应 502，实际 %d", initRec.Code)
	}
	body := initRec.Body.String()
	for _, leak := range []string{"http", "TOPSECRET", "sign=", "cdn.example.com", "exp="} {
		if strings.Contains(body, leak) {
			t.Fatalf("502 响应泄露内部细节 %q: %s", leak, body)
		}
	}
	if !strings.Contains(body, "短剧重封装初始化失败") {
		t.Fatalf("502 应返回固定中文提示，实际: %s", body)
	}

	// segment 502 同样脱敏。
	segReq := httptest.NewRequest(http.MethodGet, "/drama-remux/"+videoID+"/segment?q=720p&start=0&dur=4&token=secret-token", nil)
	segRec := httptest.NewRecorder()
	handler(segRec, segReq)
	if segRec.Code != http.StatusBadGateway {
		t.Fatalf("segment 上游失败应 502，实际 %d", segRec.Code)
	}
	segBody := segRec.Body.String()
	for _, leak := range []string{"http", "TOPSECRET", "sign=", "cdn.example.com"} {
		if strings.Contains(segBody, leak) {
			t.Fatalf("segment 502 响应泄露内部细节 %q: %s", leak, segBody)
		}
	}
	if !strings.Contains(segBody, "短剧重封装取流失败") {
		t.Fatalf("segment 502 应返回固定中文提示，实际: %s", segBody)
	}
}

func TestRedactDramaErrStripsURLQuery(t *testing.T) {
	err := errors.New(`Get "https://cdn.example.com/a/b.mp4?sign=SECRET&t=1#frag": dial tcp: timeout`)
	got := redactDramaErr(err)
	if strings.Contains(got, "SECRET") || strings.Contains(got, "sign=") || strings.Contains(got, "#frag") {
		t.Fatalf("redactDramaErr 未抹掉 query/fragment: %s", got)
	}
	if !strings.Contains(got, "https://cdn.example.com/a/b.mp4") {
		t.Fatalf("redactDramaErr 应保留 scheme/host/path: %s", got)
	}
	if !strings.Contains(got, "dial tcp: timeout") {
		t.Fatalf("redactDramaErr 应保留其余错误描述: %s", got)
	}
}
