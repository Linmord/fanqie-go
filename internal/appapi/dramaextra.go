package appapi

import (
	"errors"
	"strconv"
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
// req_type 决定服务端返哪张表（APK 7.3.9.32 VideoTimePointReqType 实测）：
//
//	1 MatchVideo              只给剧
//	2 MatchMotionComic        只给漫剧
//	3 MatchVideoAndMotionComic 剧 + 漫剧
//	4 MatchNovel              只给原著
//	5 MatchStoryVideo         故事剧
//	6 MatchComicToStory       漫画转故事
//
// 传 req_type=4 时 book_id 要填**剧**的 series_id，服务端回的是
// match_video_id=原著 id、video_cover_map 里是其他改编剧。
//
// 关键：逐集映射（NovelToVideoMap / VideoToNovelMap）只在 **7.3.x 以上**的
// 客户端画像下才下发。公共参数默认是 7.0.1（听书/正文那几条通道要旧画像），
// 用默认画像请求这里，永远只有 match_video_id + 封面表，has_ttv_info 恒 false，
// 前端就只能「查看原著」跳到第一章——用户报的「本集原著一直跳第一章」就是这个。
// 所以这里显式把版本参数抬到 7.3.9.32。
func (a *AppApi) VideoTimePoint(bookID, cookie string) (string, error) {
	return a.videoTimePoint(bookID, 0, cookie)
}

// SeriesVideoTimePoint 按剧 series_id 取当前剧自己的逐集映射。
// 用原著 book_id 查询时，服务端常只返回同一原著下“其他改编剧”的 NovelToVideoMap；
// req_type=4 才会返回当前 series 的 VideoToNovelMap（2026-12-16 实测）。
func (a *AppApi) SeriesVideoTimePoint(seriesID, cookie string) (string, error) {
	return a.videoTimePoint(seriesID, 4, cookie)
}

func (a *AppApi) videoTimePoint(bookID string, reqType int, cookie string) (string, error) {
	id := strings.TrimSpace(bookID)
	if id == "" {
		return "", errors.New("book_id 不能为空")
	}
	// 走 CellChange 而不是 GetAPPBase：CellChange 带设备作废检测与自动恢复，
	// GetAPPBase 拿到空 body 直接透传，前端只会看到 "null"。
	extra := [][2]string{
		{"book_id", id},
		{"version_code", "73932"},
		{"version_name", "7.3.9.32"},
		{"update_version_code", "73932"},
		{"manifest_version_code", "73932"},
		{"pv_player", "73932"},
	}
	if reqType > 0 {
		extra = append(extra, [2]string{"req_type", strconv.Itoa(reqType)})
	}
	return a.CellChange("/reader/video/timepoint/", extra, cookie)
}

// EmoticonList 取 App 侧表情包。book_id 可选，不带时服务端返回空列表。
func (a *AppApi) EmoticonList(bookID, cookie string) (string, error) {
	extra := [][2]string{}
	if id := strings.TrimSpace(bookID); id != "" {
		extra = append(extra, [2]string{"book_id", id})
	}
	return a.CellChange("/ugc/comment/emoticon/v", extra, cookie)
}

// 短剧相关枚举（APK 7.3.9.32 com/dragon/read/saas/ugc/model/ 实测）：
//
//	UgcRelativeType          Book=1, SeriesVideo=30
//	UgcCommentGroupTypeOutter Book=2, FakeBook=3, Danmaku=20
//	UgcNovelCommentType      UserActualComment=0
//	UgcCommentCommitSourceEnum NovelPlayletCommentAdd=12, NovelPlayletReplyAdd=13, NovelItemDanmakuAdd=1500
//
// 注意短剧评论的 group_type 是 Book(1)，不是 SeriesVideo(30)：官方客户端把
// 短剧当成一本「假书」，用 data_type=3(FakeBook) 区分。此前按 30/4/4/3 组装，
// 服务端一律返回「参数错误」。

// dramaSharkParam 短剧评论的场景标记，官方客户端每条都带。
func dramaSharkParam() map[string]any {
	return map[string]any{
		"enter_from":    "",
		"previous_page": "",
		"page_list":     "",
		"comment_type":  "playlet_comment",
	}
}

func dramaDanmakuSharkParam() map[string]any {
	return map[string]any{"type": "short_play", "aid": AID}
}

// dramaCommentBody 组装短剧评论请求体。纯函数，便于单测覆盖。
// kind: "series" 剧评（挂 seriesId，带 score）/ "ep" 集评（挂 videoId）。
// watchSeconds 是观看秒数，官方以字符串放进 trans_param.watch_duration。
//
// 剧评正文走 Book(data_type=2)，纯评分走 FakeBook(data_type=3)，集评走 NewItem(data_type=4)：
//
//	剧评：data_type=2(Book) / 3(FakeBook)  commit_source=12(NovelPlayletCommentAdd)
//	集评：data_type=4(NewItem)   commit_source=3 (NovelItemCommentAdd)
//
// 两者 group_type 都是 1(Book)，group_id 分别是 seriesId / videoId，
// business_param.book_id 都填 seriesId。
func dramaCommentBody(targetID, kind, seriesID, text string, score, watchSeconds int) map[string]any {
	groupID := strings.TrimSpace(targetID)
	bookID := strings.TrimSpace(seriesID)
	if bookID == "" {
		bookID = groupID
	}
	if watchSeconds < 0 {
		watchSeconds = 0
	}
	business := map[string]any{
		"book_id":     bookID,
		"trans_param": map[string]any{"watch_duration": strconv.Itoa(watchSeconds)},
		"shark_param": dramaSharkParam(),
	}
	dataType, commitSource := 2, 12
	if strings.TrimSpace(text) == "" {
		dataType = 3
	}
	if kind == "ep" {
		dataType, commitSource = 4, 3
	}
	body := map[string]any{
		"text":          text,
		"group_id":      groupID,
		"group_type":    1, // UgcRelativeType.Book
		"data_type":     dataType,
		"comment_type":  0, // UgcNovelCommentType.UserActualComment
		"commit_source": commitSource,
	}
	if kind != "ep" {
		// 剧评：group_id 就是 seriesId，分数放 business_param 里（不是顶层）。
		if score > 0 {
			business["score"] = score
		}
	}
	body["business_param"] = business
	return body
}

// dramaDanmakuBody 组装弹幕请求体：group_id 是单集 videoId，offset 毫秒。
func dramaDanmakuBody(videoID, seriesID, text string, offsetMS int64) map[string]any {
	groupID := strings.TrimSpace(videoID)
	bookID := strings.TrimSpace(seriesID)
	if bookID == "" {
		bookID = groupID
	}
	if offsetMS < 0 {
		offsetMS = 0
	}
	return map[string]any{
		"text":          text,
		"group_id":      groupID,
		"group_type":    30,   // UgcRelativeType.SeriesVideo
		"data_type":     20,   // UgcCommentGroupTypeOutter.Danmaku
		"comment_type":  0,    // UgcNovelCommentType.UserActualComment
		"commit_source": 1500, // NovelItemDanmakuAdd
		"business_param": map[string]any{
			"book_id":     bookID,
			"offset":      offsetMS,
			"shark_param": dramaDanmakuSharkParam(),
		},
	}
}

// dramaReplyBody 组装短剧楼中楼回复请求体。
//
// group_id 与 business_param.book_id 是同一个值（官方 AddReplyRequest 里都取
// 同一个字段），要跟随「被回复评论所在的列表」：剧评列表传 seriesId，
// 集评列表传 videoId。两者不一致时服务端找不到父评论。
func dramaReplyBody(groupID, rootID, toUserID, toReplyID, text string) map[string]any {
	bookID := strings.TrimSpace(groupID)
	body := map[string]any{
		"text":                text,
		"group_id":            bookID,
		"group_type":          1,  // Book
		"data_type":           2,  // Book：短剧回复构造器固定 Book，不跟随父评论的 3/4
		"comment_type":        0,  // UserActualComment
		"commit_source":       13, // NovelPlayletReplyAdd
		"reply_to_comment_id": strings.TrimSpace(rootID),
		"reply_to_userid":     strings.TrimSpace(toUserID),
		"business_param":      map[string]any{"book_id": bookID},
	}
	if id := strings.TrimSpace(toReplyID); id != "" {
		body["reply_to_replyid"] = id
	}
	return body
}

// DramaCommentAdd 发短剧评论。kind: "series" 剧评 / "ep" 集评。
// score 为 10 分制（前端星级 ×2），只对剧评生效。
func (a *AppApi) DramaCommentAdd(targetID, kind, seriesID, text string, score, watchSeconds int, cookie string) (any, error) {
	id := strings.TrimSpace(targetID)
	if id == "" {
		return nil, errors.New("目标 ID 不能为空")
	}
	kind, text, err := NormalizeDramaCommentInput(kind, text, score)
	if err != nil {
		return nil, err
	}
	body := dramaCommentBody(id, kind, seriesID, text, score, watchSeconds)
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
	return flattenDramaComment(c, false), nil
}

// NormalizeDramaCommentInput 校验并规范化短剧评论参数。
// 纯星级剧评允许空正文，但正文与评分不能同时为空；集评必须正文非空。
func NormalizeDramaCommentInput(kind, text string, score int) (string, string, error) {
	kind = strings.TrimSpace(kind)
	text = strings.TrimSpace(text)
	if kind != "series" && kind != "ep" {
		return "", "", errors.New("评论类型不正确")
	}
	if score < 0 || score > 10 {
		return "", "", errors.New("评分必须在 0 到 10 分之间")
	}
	if text == "" && !(kind == "series" && score > 0) {
		return "", "", errors.New("评论内容不能为空")
	}
	if len([]rune(text)) > 1000 {
		return "", "", errors.New("评论内容超过 1000 字")
	}
	return kind, text, nil
}

// DramaCommentDelete 删除自己的短剧剧评/集评。
// 删除目标类型固定为 Comment(4)，service_id 沿用评论自身的 service_id；上游会校验评论归属。
func (a *AppApi) DramaCommentDelete(commentID string, serviceID int, cookie string) (any, error) {
	id := strings.TrimSpace(commentID)
	if id == "" {
		return nil, errors.New("评论 ID 不能为空")
	}
	if serviceID < 2 || serviceID > 4 {
		return nil, errors.New("评论类型不正确")
	}
	body := dramaCommentDeleteBody(id, serviceID)
	data, err := a.commentCall("/comment/del/v1/", marshalBody(body), true, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	return data, nil
}

func dramaCommentDeleteBody(commentID string, serviceID int) map[string]any {
	return map[string]any{
		"aid":        AID,
		"comment_id": commentID,
		"data_type":  4,
		"service_id": serviceID,
	}
}

// dramaCommentDiggBody 组装短剧评论/回复点赞（取消点赞）请求体。
// 依据 APK 1.5.49 反编译（io2.a -> jk2.m0 -> CommentApiService.doActionRxJava）：
// 走新版 /novel/commentapi/comment/do_action/v1/，action_type 8=Agree / 9=CancelAgree，
// object_type 2=Comment，object_id 为评论 id，comment_type 为评论的 service_id（2/3/4），
// business_param.shark_param 带 comment_type=playlet_comment。
// 注意：该参数组合尚未经真机抓包确认，真机联调时若接口报参数错误需以此为准核对。
func dramaCommentDiggBody(commentID string, serviceID int, like bool) map[string]any {
	actionType := 9 // UgcActionType.CancelAgree
	if like {
		actionType = 8 // UgcActionType.Agree
	}
	return map[string]any{
		"action_type":  actionType,
		"object_id":    commentID,
		"object_type":  2, // UgcActionObjectType.Comment
		"comment_type": serviceID,
		"business_param": map[string]any{
			"shark_param": dramaSharkParam(),
		},
	}
}

// DramaCommentDigg 给短剧评论/回复点赞或取消点赞。
// 上游对重复点赞返回 CommentApiERR.RepeatDiggError(103010)，官方客户端按成功处理，
// 这里同样吞掉重复点赞错误，保证界面与幂等结果一致。
func (a *AppApi) DramaCommentDigg(commentID string, serviceID int, like bool, cookie string) error {
	id := strings.TrimSpace(commentID)
	if id == "" {
		return errors.New("评论 ID 不能为空")
	}
	if serviceID < 2 || serviceID > 4 {
		return errors.New("评论类型不正确")
	}
	body := dramaCommentDiggBody(id, serviceID, like)
	_, err := a.commentCall("/comment/do_action/v1/", marshalBody(body), true, COMMENT_BASE, cookie)
	if err != nil && like && isCommentDuplicateDiggError(err) {
		return nil
	}
	return err
}

// isCommentDuplicateDiggError 识别「已经点过赞」：APP 评论接口的 RepeatDiggError(103010)
// 以及可能返回的重复点赞文案。
func isCommentDuplicateDiggError(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *commentAPIError
	if errors.As(err, &apiErr) {
		return apiErr.Code == 103010
	}
	msg := err.Error()
	return strings.Contains(msg, "重复点赞") || strings.Contains(msg, "已经点过赞")
}

// DramaDanmakuAdd 发一条弹幕。offsetMS 是相对本集开头的毫秒数。
func (a *AppApi) DramaDanmakuAdd(videoID, seriesID, text string, offsetMS int64, cookie string) (any, error) {
	if strings.TrimSpace(videoID) == "" {
		return nil, errors.New("video_id 不能为空")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("弹幕内容不能为空")
	}
	body := dramaDanmakuBody(videoID, seriesID, text, offsetMS)
	// 弹幕与弹幕列表同域：官方客户端在 b 域发，走 c 域会被判参数错误。
	data, err := a.commentCall("/comment/add/v1/", marshalBody(body), true, DANMAKU_COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	c := at(data, "comment_info")
	if !fcutil.Truthy(c) {
		c = at(data, "comment")
	}
	if !fcutil.Truthy(c) {
		return nil, errors.New("番茄没有确认弹幕发送结果，请稍后刷新查看")
	}
	return flattenComment(c, false), nil
}

// DramaReplyAdd 回一条短剧评论（楼中楼）。groupID 是被回复评论所在的 group_id
// （剧评传 seriesId、集评传 videoId），toReplyID 只在回复「回复」时才传。
func (a *AppApi) DramaReplyAdd(groupID, rootID, toUserID, toReplyID, text, cookie string) (any, error) {
	if strings.TrimSpace(groupID) == "" {
		return nil, errors.New("group_id 不能为空")
	}
	if strings.TrimSpace(rootID) == "" || strings.TrimSpace(toUserID) == "" {
		return nil, errors.New("被回复的评论与用户都不能为空")
	}
	if strings.TrimSpace(text) == "" {
		return nil, errors.New("回复内容不能为空")
	}
	body := dramaReplyBody(groupID, rootID, toUserID, toReplyID, text)
	data, err := a.commentCall("/reply/add/v1/", marshalBody(body), true, COMMENT_BASE, cookie)
	if err != nil {
		return nil, err
	}
	r := at(data, "reply")
	if !fcutil.Truthy(r) {
		r = at(data, "reply_info")
	}
	if !fcutil.Truthy(r) {
		return nil, errors.New("番茄没有确认回复发送结果，请稍后刷新查看")
	}
	return flattenDramaComment(r, true), nil
}
