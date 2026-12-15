package appapi

import (
	"errors"
	"strings"

	"fanqie-go/internal/fcutil"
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
	// 走 CellChange 而不是 GetAPPBase：CellChange 带设备作废检测与自动恢复，
	// GetAPPBase 拿到空 body 直接透传，前端只会看到 "null"。
	return a.CellChange("/reader/video/timepoint/", [][2]string{{"book_id", id}}, cookie)
}

// EmoticonList 取 App 侧表情包。book_id 可选，不带时服务端返回空列表。
func (a *AppApi) EmoticonList(bookID, cookie string) (string, error) {
	extra := [][2]string{}
	if id := strings.TrimSpace(bookID); id != "" {
		extra = append(extra, [2]string{"book_id", id})
	}
	return a.CellChange("/ugc/comment/emoticon/v", extra, cookie)
}

// DramaCommentAdd 发短剧评论。kind: "series" 剧评 / "ep" 集评。
//
// 段评（小说正文）走 CommentAdd：group_type=15、commit_source=2。
// 短剧集评沿用评论域但换整套枚举：group_type=30（SeriesVideo）、
// comment_source=4（NovelItemComment）、comment_type=4（NewItem）、
// commit_source=3（NovelItemCommentAdd）。
// 剧评用书评口径：group_type=1、comment_source=1、comment_type=2、commit_source=2，
// 并带 score（10 分制，前端星级 ×2）。
//
// 剧评的「观看满 5 分钟」是服务端校验，不满足会返回业务错误码，
// 这里原样上抛，由前端把错误文案回显，不做本地拦截。
func (a *AppApi) DramaCommentAdd(targetID, kind, seriesID, text string, score int, cookie string) (any, error) {
	id := strings.TrimSpace(targetID)
	if id == "" {
		return nil, errors.New("目标 ID 不能为空")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("评论内容不能为空")
	}
	body := map[string]any{
		"text":      text,
		"group_id":  id,
		"data_type": 1,
	}
	if kind == "ep" {
		body["group_type"] = 30
		body["comment_source"] = 4
		body["comment_type"] = 4
		body["commit_source"] = 3
		bookID := strings.TrimSpace(seriesID)
		if bookID == "" {
			bookID = id
		}
		body["business_param"] = map[string]any{"book_id": bookID, "need_count": false}
	} else {
		body["group_type"] = 1
		body["comment_source"] = 1
		body["comment_type"] = 2
		body["commit_source"] = 2
		if score > 0 {
			body["score"] = score
		}
		body["business_param"] = map[string]any{"book_id": id, "need_count": false}
	}
	data, err := a.commentCall("/comment/add/v1/", marshalBody(body), true, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	c := at(data, "comment_info")
	if !fcutil.Truthy(c) {
		c = at(data, "comment")
	}
	if !fcutil.Truthy(c) {
		return nil, errors.New("番茄没有确认评论发送结果，请稍后刷新查看")
	}
	return flattenComment(c, false), nil
}
