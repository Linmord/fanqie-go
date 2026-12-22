package appapi

import (
	"strings"
	"testing"
)

func TestComicImagesParseLowQualityVariant(t *testing.T) {
	highMD5 := strings.Repeat("a", 32)
	lowMD5 := strings.Repeat("b", 32)
	raw := `{
		"encrypt": false,
		"picInfos": [{"picUrl":"https://example.com/high.jpg","width":1000,"height":1500,"md5":"` + highMD5 + `"}],
		"lowPicInfos": [{"picUrl":"https://example.com/low.jpg","width":480,"height":720,"md5":"` + lowMD5 + `"}]
	}`
	images := comicImagesFromJSON(raw)
	if len(images) != 1 {
		t.Fatalf("want 1 image, got %d", len(images))
	}
	url, _, md5, width, height := images[0].Variant("low")
	if md5 != lowMD5 || url != "https://example.com/low.jpg" || width != 480 || height != 720 {
		t.Fatalf("unexpected low variant: url=%q md5=%q size=%dx%d", url, md5, width, height)
	}
	url, _, md5, width, height = images[0].Variant("high")
	if md5 != highMD5 || url != "https://example.com/high.jpg" || width != 1000 || height != 1500 {
		t.Fatalf("unexpected high variant: url=%q md5=%q size=%dx%d", url, md5, width, height)
	}
}

func TestComicLowVariantFallsBackToOriginal(t *testing.T) {
	highMD5 := strings.Repeat("c", 32)
	im := ComicImage{MD5: highMD5, URL: "https://example.com/high.jpg", Width: 900, Height: 1200}
	url, _, md5, width, height := im.Variant("low")
	if md5 != highMD5 || url != im.URL || width != 900 || height != 1200 {
		t.Fatalf("low without lowPicInfos should fall back to original: %q %q %dx%d", url, md5, width, height)
	}
}
