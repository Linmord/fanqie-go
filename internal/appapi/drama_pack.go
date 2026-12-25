package appapi

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"strconv"
	"strings"
)

// BookPackFieldsPath 是 App 官方的 book_pack_fields 通道，用来查短剧合集/多季信息。
// 《算死仙》这类没有原著（related_novel_book_id 为空）的短剧，播放页无法从原著
// 封面表拿到季列表，只能走这个接口的 album_series_ids。
const BookPackFieldsPath = "/reading/distribution/book_pack_fields/inner_feed_detail/v1/"

// DefaultDramaAlbumFields 是已验证可用的 pack 字段集合；传未解锁字段会报
// 200001「有字段不支持pack」，所以默认只带这几个。
var DefaultDramaAlbumFields = []string{
	"album_series_ids",
	"is_multi_season",
	"album_id",
	"album_serial_count",
	"series_in_album_order",
}

// BookPackAlbumInfo 是 book_pack_fields 返回里单部剧的合集信息。
// 所有 ID 一律保留十进制字符串，避免 19 位整数经过 float64 舍入后丢精度。
type BookPackAlbumInfo struct {
	SeriesID           string
	AlbumID            string
	AlbumSerialCount   int
	AlbumSeriesIDs     []string
	SeriesInAlbumOrder int
	IsMultiSeason      int
}

// BookPackFieldsSeries 查询一部短剧的合集/多季信息。
// req_ids 必须是 uint64 数字数组（传字符串数组服务端会报 HTTP 400）。
func (a *AppApi) BookPackFieldsSeries(seriesID string, fields []string, cookie string) (map[string]BookPackAlbumInfo, error) {
	seriesID = strings.TrimSpace(seriesID)
	if seriesID == "" {
		return nil, errors.New("series_id 不能为空")
	}
	id, err := strconv.ParseUint(seriesID, 10, 64)
	if err != nil {
		return nil, fmt.Errorf("series_id 格式不正确")
	}
	if len(fields) == 0 {
		fields = DefaultDramaAlbumFields
	}
	body := marshalBody(map[string]any{
		"book_pack_channel": "inner_feed_detail",
		"req_ids":           []uint64{id},
		"req_fields":        fields,
	})
	raw, err := a.PostAPPBase(PLAYER_HOST, BookPackFieldsPath, nil, body, cookie)
	if err != nil {
		return nil, err
	}
	return parseBookPackAlbumInfo(raw)
}

// parseBookPackAlbumInfo 解析 book_pack_fields 响应。必须用 json.Decoder + UseNumber，
// 否则 album_series_ids 里的 19 位数字会被 float64 舍入成 ...672000 这种坏 ID。
func parseBookPackAlbumInfo(raw string) (map[string]BookPackAlbumInfo, error) {
	dec := json.NewDecoder(bytes.NewReader([]byte(raw)))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, fmt.Errorf("解析 book_pack_fields 响应失败: %w", err)
	}
	root, _ := v.(map[string]any)
	if root == nil {
		return nil, errors.New("book_pack_fields 响应不是 JSON 对象")
	}
	if code := packInt(at(root, "code")); code != 0 {
		return nil, fmt.Errorf("book_pack_fields 接口返回 code=%d %s", code, packStr(at(root, "message")))
	}
	data, _ := root["data"].(map[string]any)
	out := make(map[string]BookPackAlbumInfo, len(data))
	for key, rawEntry := range data {
		entry, _ := rawEntry.(map[string]any)
		if entry == nil {
			continue
		}
		album, _ := entry["album_info"].(map[string]any)
		expand, _ := entry["expand_info"].(map[string]any)
		info := BookPackAlbumInfo{
			SeriesID:           key,
			AlbumID:            packID(at(album, "album_id")),
			AlbumSerialCount:   packInt(at(album, "album_serial_count")),
			SeriesInAlbumOrder: packInt(at(album, "series_in_album_order")),
			IsMultiSeason:      packInt(at(expand, "is_multi_season")),
		}
		if list, ok := at(album, "album_series_ids").([]any); ok {
			info.AlbumSeriesIDs = make([]string, 0, len(list))
			for _, item := range list {
				if id := packID(item); id != "" {
					info.AlbumSeriesIDs = append(info.AlbumSeriesIDs, id)
				}
			}
		}
		out[key] = info
	}
	return out, nil
}

// packID 把 JSON 里的 ID 原样转成十进制字符串；json.Number 直接取字面量，不走 float64。
func packID(v any) string {
	switch t := v.(type) {
	case nil:
		return ""
	case string:
		return strings.TrimSpace(t)
	case json.Number:
		return t.String()
	case float64:
		// 仅在非 UseNumber 解析路径出现；整数 ID 尽量按十进制输出。
		if t == float64(int64(t)) {
			return strconv.FormatInt(int64(t), 10)
		}
		return strconv.FormatFloat(t, 'f', -1, 64)
	default:
		return ""
	}
}

func packStr(v any) string {
	if s, ok := v.(string); ok {
		return s
	}
	return packID(v)
}

func packInt(v any) int {
	switch t := v.(type) {
	case json.Number:
		if n, err := t.Int64(); err == nil {
			return int(n)
		}
		if f, err := t.Float64(); err == nil {
			return int(f)
		}
		return 0
	case float64:
		return int(t)
	case string:
		if n, err := strconv.Atoi(strings.TrimSpace(t)); err == nil {
			return n
		}
		return 0
	case bool:
		if t {
			return 1
		}
		return 0
	default:
		return 0
	}
}
