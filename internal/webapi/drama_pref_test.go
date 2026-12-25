package webapi

import (
	"os"
	"path/filepath"
	"testing"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
)

func TestPickPlayableDramaResolutionPrefCodecOrder(t *testing.T) {
	sameLabel := []dramaResolution{
		{label: "720p", height: 720, codec: "bytevc2", bitrate: 800, url: "vvc"},
		{label: "720p", height: 720, codec: "bytevc1", bitrate: 1800, url: "hevc"},
		{label: "720p", height: 720, codec: "h264", bitrate: 2500, url: "h264"},
	}
	for _, hevc := range []bool{true, false} {
		if got := pickPlayableDramaResolutionPref(sameLabel, "720p", hevc); got != 2 {
			t.Fatalf("hevc=%v 同档位应优先 H.264，got=%d", hevc, got)
		}
	}
	noH264 := sameLabel[:2]
	if got := pickPlayableDramaResolutionPref(noH264, "720p", true); got != 1 {
		t.Fatalf("hevc=true 应优先 HEVC，got=%d", got)
	}
	if got := pickPlayableDramaResolutionPref(noH264, "720p", false); got != 0 {
		t.Fatalf("hevc=false 应在 HEVC/VVC 中选低码率 VVC，got=%d", got)
	}

	mixed := []dramaResolution{
		{label: "360p", height: 360, codec: "bytevc2", bitrate: 400},
		{label: "720p", height: 720, codec: "h264", bitrate: 1500},
		{label: "720p", height: 720, codec: "bytevc2", bitrate: 900},
		{label: "1080p", height: 1080, codec: "bytevc2", bitrate: 3000},
	}
	if got := pickPlayableDramaResolutionPref(mixed, "720p", false); got != 1 {
		t.Fatalf("720p 不应被 VVC 覆盖，got=%d", got)
	}
	if got := pickPlayableDramaResolutionPref(mixed, "", true); got != 3 {
		t.Fatalf("自动档应取最高 1080p，got=%d", got)
	}
}

func TestDramaPlayableVariantWithPref(t *testing.T) {
	u := dramaURL{resolutions: []dramaResolution{
		{label: "720p", width: 1280, height: 720, codec: "bytevc1", bitrate: 2000, url: "hevc", spadeA: "kh"},
		{label: "720p", width: 1280, height: 720, codec: "bytevc2", bitrate: 900, url: "vvc", spadeA: "kv"},
	}}
	got, err := dramaPlayableVariantWithPref(u, "720p", true)
	if err != nil || got.codec != "bytevc1" || got.url != "hevc" || got.quality != "720p" {
		t.Fatalf("hevc=true 选档错误: %+v err=%v", got, err)
	}
	got, err = dramaPlayableVariantWithPref(u, "720p", false)
	if err != nil || got.codec != "bytevc2" || got.url != "vvc" || got.quality != "720p" {
		t.Fatalf("hevc=false 选档错误: %+v err=%v", got, err)
	}
}

func TestDramaArtifactIDAndAmbiguousVariantCache(t *testing.T) {
	prevRoot := filepath.Dir(fcutil.DataDir())
	fcutil.SetRoot(t.TempDir())
	defer fcutil.SetRoot(prevRoot)

	const videoID = "7600000000000009001"
	writeDramaQualityMeta(videoID, []dramaResolution{
		{label: "720p", width: 1280, height: 720, codec: "bytevc1", bitrate: 2000},
		{label: "720p", width: 1280, height: 720, codec: "bytevc2", bitrate: 900},
		{label: "1080p", width: 1920, height: 1080, codec: "bytevc1", bitrate: 4000},
	})

	if got, want := DramaArtifactID(videoID, "720p", "bytevc1"), videoID+"_720p_hevc"; got != want {
		t.Fatalf("HEVC artifact = %q, want %q", got, want)
	}
	if got, want := DramaArtifactID(videoID, "720p", "bytevc2"), videoID+"_720p_vvc"; got != want {
		t.Fatalf("VVC artifact = %q, want %q", got, want)
	}
	if got, want := DramaArtifactID(videoID, "1080p", "bytevc1"), videoID+"_1080p"; got != want {
		t.Fatalf("非歧义档 artifact = %q, want %q", got, want)
	}

	keysHevc := dramaCachedVariantKeysPref(videoID, "720p", true)
	if len(keysHevc) == 0 || keysHevc[0] != videoID+"_720p_hevc" {
		t.Fatalf("hevc=true keys = %v", keysHevc)
	}
	foundVVC, foundLegacy := false, false
	for _, k := range keysHevc {
		if k == videoID+"_720p_vvc" {
			foundVVC = true
		}
		if k == videoID+"_720p" {
			foundLegacy = true
		}
	}
	if !foundVVC || !foundLegacy {
		t.Fatalf("应包含另一编码与旧无后缀兼容键: %v", keysHevc)
	}
	keysNoHevc := dramaCachedVariantKeysPref(videoID, "720p", false)
	if len(keysNoHevc) == 0 || keysNoHevc[0] != videoID+"_720p_vvc" {
		t.Fatalf("hevc=false keys = %v", keysNoHevc)
	}

	dir := filepath.Join(fcutil.DataDir(), "drama")
	seriesDir := filepath.Join(dir, "series-pref")
	if err := os.MkdirAll(seriesDir, 0o755); err != nil {
		t.Fatal(err)
	}
	mp4 := []byte{
		0, 0, 0, 16, 'f', 't', 'y', 'p', 'i', 's', 'o', 'm', 0, 0, 0, 0,
		0, 0, 0, 8, 'm', 'o', 'o', 'v',
		0, 0, 0, 8, 'm', 'd', 'a', 't',
	}
	hevcPath := filepath.Join(seriesDir, videoID+"_720p_hevc.mp4")
	vvcPath := filepath.Join(seriesDir, videoID+"_720p_vvc.mp4")
	if err := os.WriteFile(hevcPath, mp4, 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vvcPath, mp4, 0o644); err != nil {
		t.Fatal(err)
	}
	dramavid.InvalidateDirCache(dir)

	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "720p", true); !ok || got != hevcPath {
		t.Fatalf("hevc=true path = %q, %v; want %q", got, ok, hevcPath)
	}
	if got, ok := CachedDramaVariantPathWithPref(dir, videoID, "720p", false); !ok || got != vvcPath {
		t.Fatalf("hevc=false path = %q, %v; want %q", got, ok, vvcPath)
	}
}
