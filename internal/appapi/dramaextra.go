package appapi

import (
	"errors"
	"strings"
)

// VideoTimePoint 取「剧集 ↔ 原著章节」映射，走 reading 域。
//
// 实测（2026-12-15，APK 7.3.9.32）：
//
//	GET /reader/video/timepoint/?book_id=<book_id>
//
// 响应 data 里与映射相关的字段：
//
//	has_ttv_info            bool
//	match_video_id          主改编剧 series_id
//	video_cover_map         {series_id: cover}
//	VideoToNovelMap         {video_id: [VideoToNovelData]}
//	NovelToVideoMap         {item_id:  [NovelToVideoData]}
//	TtvVideoToNovelMap      同上，ttv 版
//
// 匿名请求 has_ttv_info 实测为 false，只剩 match_video_id 可用；
// 带登录 Cookie 再请求一次若仍为 false，说明该书的映射尚未生成。
func (a *AppApi) VideoTimePoint(bookID, cookie string) (string, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return "", errors.New("book_id 不能为空")
	}
	return a.GetAPPBase(APP_BASE, "/reader/video/timepoint/", [][2]string{{"book_id", id}}, cookie)
}

// EmoticonList 取 App 侧表情包。book_id 可选，不带时服务端返回空列表。
func (a *AppApi) EmoticonList(bookID, cookie string) (string, error) {
	extra := [][2]string{}
	if id := strings.TrimSpace(bookID); id != "" {
		extra = append(extra, [2]string{"book_id", id})
	}
	return a.GetAPPBase(APP_BASE, "/ugc/comment/emoticon/v", extra, cookie)
}
