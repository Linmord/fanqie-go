package main

import (
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
	"image/png"
	"testing"

	"github.com/gen2brain/h265/heic"
)

func TestEncodeHEICJPEG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 3, 2))
	for y := 0; y < 2; y++ {
		for x := 0; x < 3; x++ {
			img.Set(x, y, color.NRGBA{R: uint8(40 + x*50), G: uint8(80 + y*60), B: 140, A: 255})
		}
	}
	var src bytes.Buffer
	if err := heic.Encode(&src, img, heic.EncodeOptions{Quality: 80}); err != nil {
		t.Fatalf("heic.Encode: %v", err)
	}
	jpg, err := encodeHEICJPEG(src.Bytes())
	if err != nil {
		t.Fatalf("encodeHEICJPEG: %v", err)
	}
	got, err := jpeg.Decode(bytes.NewReader(jpg))
	if err != nil {
		t.Fatalf("jpeg.Decode: %v", err)
	}
	if got.Bounds().Dx() != 3 || got.Bounds().Dy() != 2 {
		t.Fatalf("bounds = %v, want 3x2", got.Bounds())
	}
}

func TestPrepareWebImageAcceptsCDNConvertedJPEG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 4, 3))
	var src bytes.Buffer
	if err := jpeg.Encode(&src, img, &jpeg.Options{Quality: 80}); err != nil {
		t.Fatal(err)
	}
	got, kind, err := prepareWebImage(src.Bytes())
	if err != nil || kind != "jpg" {
		t.Fatalf("prepareWebImage(jpeg) = kind %q, err %v", kind, err)
	}
	if !bytes.Equal(got, src.Bytes()) {
		t.Fatal("已经是 JPEG 的 CDN 图片应原样返回")
	}
}

func TestPrepareWebImageConvertsPNG(t *testing.T) {
	img := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	var src bytes.Buffer
	if err := png.Encode(&src, img); err != nil {
		t.Fatal(err)
	}
	got, kind, err := prepareWebImage(src.Bytes())
	if err != nil || kind != "jpg" {
		t.Fatalf("prepareWebImage(png) = kind %q, err %v", kind, err)
	}
	if _, err := jpeg.Decode(bytes.NewReader(got)); err != nil {
		t.Fatalf("转换后的 JPEG 无法解码: %v", err)
	}
}
