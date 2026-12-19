package chapters

import (
	"strings"
	"testing"

	"fanqie-go/internal/appapi"
)

func TestImageCacheIDSeparatesSharedMD5LowVariant(t *testing.T) {
	md5 := strings.Repeat("d", 32)
	shared := appapi.ComicImage{
		MD5:    md5,
		URL:    "https://example.com/high.jpg",
		LowMD5: md5,
		LowURL: "https://example.com/low.jpg",
	}
	if got := ImageCacheID(shared, "high"); got != md5 {
		t.Fatalf("high cache id = %q", got)
	}
	if got := ImageCacheID(shared, "low"); got != md5+"_low" {
		t.Fatalf("low with shared md5 should get _low suffix, got %q", got)
	}
	if !ValidImageID(md5 + "_low") {
		t.Fatal("_low derivative id should be accepted by gateway validation")
	}
	otherMD5 := strings.Repeat("e", 32)
	distinct := shared
	distinct.LowMD5 = otherMD5
	if got := ImageCacheID(distinct, "low"); got != otherMD5 {
		t.Fatalf("low with distinct md5 should use its own md5, got %q", got)
	}
	noLow := appapi.ComicImage{MD5: md5, URL: "https://example.com/high.jpg"}
	if got := ImageCacheID(noLow, "low"); got != md5 {
		t.Fatalf("missing low variant should reuse high id, got %q", got)
	}
}
