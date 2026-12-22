package dramavid

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
)

func writeMinimalMP4(t *testing.T, name string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), name)
	data := []byte{
		0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0,
		0, 0, 0, 8, 'm', 'o', 'o', 'v',
		0, 0, 0, 8, 'm', 'd', 'a', 't',
	}
	if err := os.WriteFile(path, data, 0o644); err != nil {
		t.Fatal(err)
	}
	return path
}

func TestKeyHex(t *testing.T) {
	// 真实样片（api/fplaytest/model.json 里那一集的 spade_a）
	spade := "k7wdxGeLG/FQux/rV5Ee7VKVFdtaoSPacaI57XKRCe5apxKEhA=="
	want := "2bc9ec34890c1d3b077cac9a072dbf93"
	got, err := KeyHex(spade)
	if err != nil {
		t.Fatalf("KeyHex 报错: %v", err)
	}
	if got != want {
		t.Fatalf("KeyHex = %q，期望 %q", got, want)
	}
}

func TestKeyHexEmpty(t *testing.T) {
	if _, err := KeyHex("  "); err == nil {
		t.Fatal("空 spade_a 应该报错")
	}
}

func TestKeyHexGarbage(t *testing.T) {
	if _, err := KeyHex("abc"); err == nil {
		t.Fatal("坏 base64 应该报错")
	}
}

func TestTranscodeEncryptedSavesUnencryptedSourceWithoutKey(t *testing.T) {
	root := t.TempDir()
	dramaDir := filepath.Join(root, "drama")
	seriesDir := filepath.Join(dramaDir, "plain-series")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	plainData, err := os.ReadFile(writeMinimalMP4(t, "plain.mp4"))
	if err != nil {
		t.Fatal(err)
	}
	encPath := filepath.Join(seriesDir, "plain-video-1.enc.part")
	if err := os.WriteFile(encPath, plainData, 0o644); err != nil {
		t.Fatal(err)
	}
	out, err := TranscodeEncrypted(dramaDir, encPath, Source{
		VideoID: "plain-video-1", SeriesID: "plain-series", Codec: "bytevc1",
	}, t.Logf, nil)
	if err != nil {
		t.Fatalf("未加密源不应要求密钥：%v", err)
	}
	if want := filepath.Join(seriesDir, "plain-video-1.mp4"); out != want {
		t.Fatalf("输出路径 = %q，想要 %q", out, want)
	}
	got, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	if !bytes.Equal(got, plainData) {
		t.Fatal("未加密源保存后内容应保持不变")
	}
	if _, err := os.Stat(encPath); !os.IsNotExist(err) {
		t.Fatalf("下载临时文件应被清理：%v", err)
	}
}

func TestValidID(t *testing.T) {
	if !ValidID("7709460605186346008") {
		t.Fatal("正常 vid 应通过")
	}
	for _, bad := range []string{"", "../etc/passwd", "abc", "a/b"} {
		if ValidID(bad) {
			t.Fatalf("%q 应该被拒绝", bad)
		}
	}
}

func TestLocatePathUsesSeriesDirectoryIndex(t *testing.T) {
	dir := t.TempDir()
	t.Cleanup(func() { invalidateDirIndex(dir) })

	firstID := "7709460605186346001"
	firstDir := filepath.Join(dir, "series-a")
	if err := os.MkdirAll(firstDir, 0o755); err != nil {
		t.Fatal(err)
	}
	firstPath := filepath.Join(firstDir, firstID+".mp4")
	if err := os.WriteFile(firstPath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if got, ok := locatePath(dir, firstID); !ok || got != firstPath {
		t.Fatalf("locatePath(%q) = %q, %v; want %q", firstID, got, ok, firstPath)
	}

	secondID := "7709460605186346002"
	secondDir := filepath.Join(dir, "series-b")
	if err := os.MkdirAll(secondDir, 0o755); err != nil {
		t.Fatal(err)
	}
	secondPath := filepath.Join(secondDir, secondID+".mp4")
	if err := os.WriteFile(secondPath, []byte("video"), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, ok := locatePath(dir, secondID); ok {
		t.Fatal("目录索引未失效前不应看到刚新增的文件")
	}
	invalidateDirIndex(dir)
	if got, ok := locatePath(dir, secondID); !ok || got != secondPath {
		t.Fatalf("失效重建后 locatePath(%q) = %q, %v; want %q", secondID, got, ok, secondPath)
	}
}

func TestDirectDownloadClientBypassesEnvironmentProxy(t *testing.T) {
	t.Setenv("HTTP_PROXY", "http://127.0.0.1:1")
	t.Setenv("HTTPS_PROXY", "http://127.0.0.1:1")
	transport, ok := directDownloadClient.Transport.(*http.Transport)
	if !ok || transport == nil {
		t.Fatalf("directDownloadClient.Transport = %T", directDownloadClient.Transport)
	}
	if transport.Proxy != nil {
		t.Fatal("短剧片源下载器不应走环境代理")
	}
}

func TestDirectDownloadClientDropsRefererOnRedirect(t *testing.T) {
	var gotReferer string
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/start" {
			http.Redirect(w, r, "/file", http.StatusFound)
			return
		}
		gotReferer = r.Header.Get("Referer")
		w.WriteHeader(http.StatusOK)
	}))
	defer server.Close()

	resp, err := directDownloadClient.Get(server.URL + "/start")
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d", resp.StatusCode)
	}
	if gotReferer != "" {
		t.Fatalf("redirect referer = %q, want empty", gotReferer)
	}
}

func TestValidMP4File(t *testing.T) {
	good := writeMinimalMP4(t, "good.mp4")
	if !validMP4File(good) {
		t.Fatal("完整的 ftyp/moov/mdat 应判定可用")
	}
	dir := t.TempDir()
	cases := map[string][]byte{
		"fake.mp4":      []byte("video"),
		"ftyp-only.mp4": {0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0},
		"truncated.mp4": {0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0},
		"payload.mp4":   {0, 0, 0, 20, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0, 0, 0, 0, 8},
	}
	for name, data := range cases {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0o644); err != nil {
			t.Fatal(err)
		}
		if validMP4File(path) {
			t.Fatalf("%s 不应判定可用", name)
		}
	}
}
