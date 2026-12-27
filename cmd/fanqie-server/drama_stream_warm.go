package main

import (
	"context"
	"encoding/hex"
	"log"
	"strings"
	"time"

	"fanqie-go/internal/dramavid"
	"fanqie-go/internal/fcutil"
	"fanqie-go/internal/webapi"
)

// warmDramaStreamFirstBlock 是 service 轻预热注入到 cmd 层的 hook：
// 复用正式播放的 CENC 计划缓存，并预拉首个 2 MiB block 到流式 block cache。
func warmDramaStreamFirstBlock(videoID, quality string, src webapi.DramaSource) {
	if src.URL == "" || src.Direct || !src.Encrypt {
		return
	}
	ctx, cancel := context.WithTimeout(context.Background(), 25*time.Second)
	defer cancel()
	keyHex, err := dramavid.KeyHex(src.SpadeA)
	if err != nil {
		log.Printf("短剧预热 %s 密钥推导失败：%v", videoID, err)
		return
	}
	key, err := hex.DecodeString(keyHex)
	if err != nil || len(key) != 16 {
		log.Printf("短剧预热 %s 密钥格式不对", videoID)
		return
	}
	entry, err := loadDramaCencEntry(ctx, videoID, quality, src, key, false)
	if err != nil {
		log.Printf("短剧预热 %s CENC 计划失败：%v", videoID, err)
		return
	}
	codec := src.Codec
	if entry.plan != nil && entry.plan.VideoCodec() != "" {
		codec = entry.plan.VideoCodec()
	}
	if !isBrowserPlayableDramaCodec(codec) && !isDramaVVCCodec(codec) {
		return
	}
	entryQuality := strings.TrimSpace(src.Quality)
	if entryQuality == "" {
		entryQuality = quality
	}
	cacheKey := dramaCencBlockCacheKey(videoID, entryQuality, codec, entry.total, key)
	artifact := webapi.DramaArtifactID(videoID, entryQuality, codec)
	finalPath := dramavid.PathOf(fcutil.Paths().Drama, artifact)
	fetch := func(ctx context.Context, start, end int64) ([]byte, error) {
		return fetchDramaCencChunk(ctx, entry, start, end)
	}
	if _, err := dramavid.DefaultStreamCache().ReadBlockWithDeclaredHeight(ctx, cacheKey, 0, entry.total, finalPath, src.Height, fetch); err != nil {
		log.Printf("短剧预热 %s 首块失败：%v", videoID, err)
	}
}
