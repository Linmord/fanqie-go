package appapi

import (
	"errors"
	"strconv"
	"strings"
)

// 社区/圈子帖子互动写接口（抓包来源：APP 7.5.1 详情页，均走 api5-normal-sinfonlineb 域）。
// 说明：复用 commentCall 的发签名/解析与 *commentAPIError（保留上游 code 与 message），
// 上游拒绝（例如命中原生风控码 103012）会原样返回 error，不伪造成功。

const r4WriteHost = DANMAKU_COMMENT_HOST

func communitySharkParam() map[string]any {
	return map[string]any{
		"enter_from":    "IdeaPostActivity",
		"previous_page": "ForumActivity",
		"page_list":     "MainFragmentActivity,ForumActivity,IdeaPostActivity",
	}
}

func communityWriteBusiness(bookID string) map[string]any {
	return map[string]any{
		"read_item_cnt":           0,
		"ignore_urge_rule":        false,
		"text_feature":            map[string]any{},
		"score":                   0,
		"book_id":                 strings.TrimSpace(bookID),
		"is_confirm_request":      false,
		"shark_param":             communitySharkParam(),
		"has_aigc_content":        false,
		"video_is_muted":          0,
		"offset":                  0,
		"from_famous_comment_id":  0,
		"support_para_audio_play": false,
		"audio_duration":          0,
		"is_voice_to_text":        0,
		"log_extra":               map[string]any{},
	}
}

// CommunityPostCommentAdd 发表社区/圈子帖子评论（/novel/commentapi/comment/add/v1/）。
func (a *AppApi) CommunityPostCommentAdd(postID, bookID, text, cookie string) (map[string]any, error) {
	postID = strings.TrimSpace(postID)
	text = strings.TrimSpace(text)
	if postID == "" {
		return nil, errors.New("postId 不能为空")
	}
	if text == "" {
		return nil, errors.New("评论内容不能为空")
	}
	body := marshalBody(buildPostCommentAddBody(postID, bookID, text))
	data, err := a.commentCall("/novel/commentapi/comment/add/v1/", body, true, r4WriteHost, cookie)
	if err != nil {
		return nil, err
	}
	if m, ok := data.(map[string]any); ok {
		if at(m, "comment_info") == nil && at(m, "comment") == nil {
			return nil, errors.New("番茄没有确认评论发送结果，请稍后刷新查看")
		}
		return m, nil
	}
	return nil, errors.New("番茄没有确认评论发送结果，请稍后刷新查看")
}

// CommunityPostCommentReply 回复某条社区帖子评论（/novel/commentapi/reply/add/v1/）。
// toReplyID 是楼中楼里被回复的回复 id（可选）。
func (a *AppApi) CommunityPostCommentReply(postID, commentID, toUserID, toReplyID, bookID, text, cookie string) (map[string]any, error) {
	postID = strings.TrimSpace(postID)
	commentID = strings.TrimSpace(commentID)
	text = strings.TrimSpace(text)
	if postID == "" {
		return nil, errors.New("postId 不能为空")
	}
	if commentID == "" {
		return nil, errors.New("commentId 不能为空")
	}
	if text == "" {
		return nil, errors.New("回复内容不能为空")
	}
	body := marshalBody(buildPostCommentReplyBody(postID, commentID, strings.TrimSpace(toUserID), strings.TrimSpace(toReplyID), bookID, text))
	data, err := a.commentCall("/novel/commentapi/reply/add/v1/", body, true, r4WriteHost, cookie)
	if err != nil {
		return nil, err
	}
	if m, ok := data.(map[string]any); ok {
		if at(m, "reply") == nil && at(m, "reply_info") == nil {
			return nil, errors.New("番茄没有确认回复发送结果，请稍后刷新查看")
		}
		return m, nil
	}
	return nil, errors.New("番茄没有确认回复发送结果，请稍后刷新查看")
}

// CommunityPostCommentDelete 删除自己的评论/回复（/novel/commentapi/comment/del/v1/）。
// isReply=true 时 data_type=9（回复），否则 data_type=4（一级评论）。
func (a *AppApi) CommunityPostCommentDelete(commentID string, isReply bool, serviceID, cookie string) (map[string]any, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, errors.New("commentId 不能为空")
	}
	svc := 11
	if v, err := strconv.Atoi(strings.TrimSpace(serviceID)); err == nil && v > 0 {
		svc = v
	}
	body := marshalBody(buildPostCommentDeleteBody(commentID, isReply, svc))
	data, err := a.commentCall("/novel/commentapi/comment/del/v1/", body, true, r4WriteHost, cookie)
	if err != nil {
		return nil, err
	}
	if m, ok := data.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// CommunityPostLike 点赞/取消点赞帖子（/novel/articleapi/do_action/v1/）。
// like=true 用 action_type=3，like=false 用 action_type=4。
func (a *AppApi) CommunityPostLike(postID string, like bool, cookie string) (map[string]any, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, errors.New("postId 不能为空")
	}
	body := marshalBody(buildPostLikeBody(postID, like))
	data, err := a.commentCall("/novel/articleapi/do_action/v1/", body, true, r4WriteHost, cookie)
	if err != nil {
		return nil, err
	}
	if m, ok := data.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// CommunityPostCommentLike 点赞/取消点赞评论（/novel/commentapi/comment/do_action/v1/）。
// like=true 用 action_type=8，like=false 用 action_type=9。
func (a *AppApi) CommunityPostCommentLike(commentID string, like bool, cookie string) (map[string]any, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, errors.New("commentId 不能为空")
	}
	body := marshalBody(buildPostCommentLikeBody(commentID, like))
	data, err := a.commentCall("/novel/commentapi/comment/do_action/v1/", body, true, r4WriteHost, cookie)
	if err != nil {
		return nil, err
	}
	if m, ok := data.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// UGCUserFollow 关注/取消关注用户（/reading/ugc/general/follow/v）。
// follow=true 用 action_type=1，follow=false 用 action_type=0。
func (a *AppApi) UGCUserFollow(userID string, follow bool, cookie string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("userId 不能为空")
	}
	body := marshalBody(buildUserFollowBody(userID, follow))
	data, err := a.commentCall("/reading/ugc/general/follow/v", body, true, r4WriteHost, cookie)
	if err != nil {
		return nil, err
	}
	if m, ok := data.(map[string]any); ok {
		return m, nil
	}
	return map[string]any{}, nil
}

// ---- 纯函数：请求体构造（便于单测对齐 APP 7.5.1 抓包字段） ----

func buildPostCommentAddBody(postID, bookID, text string) map[string]any {
	return map[string]any{
		"commit_source":  10,
		"group_id":       postID,
		"group_type":     3,
		"data_type":      11,
		"text":           text,
		"business_param": communityWriteBusiness(bookID),
		"aid":            1967,
	}
}

func buildPostCommentReplyBody(postID, commentID, toUserID, toReplyID, bookID, text string) map[string]any {
	body := map[string]any{
		"commit_source":       11,
		"group_id":            postID,
		"reply_to_comment_id": commentID,
		"group_type":          3,
		"data_type":           11,
		"text":                text,
		"reply_to_userid":     toUserID,
		"business_param":      communityWriteBusiness(bookID),
		"aid":                 1967,
	}
	if rid := strings.TrimSpace(toReplyID); rid != "" {
		body["reply_to_replyid"] = rid
	}
	return body
}

func buildPostCommentDeleteBody(commentID string, isReply bool, serviceID int) map[string]any {
	dataType := 4
	if isReply {
		dataType = 9
	}
	return map[string]any{
		"comment_id": commentID,
		"service_id": serviceID,
		"data_type":  dataType,
		"aid":        1967,
	}
}

func buildPostLikeBody(postID string, like bool) map[string]any {
	action := 4
	if like {
		action = 3
	}
	return map[string]any{
		"object_id":   postID,
		"object_type": 4,
		"action_type": action,
		"aid":         1967,
		"business_param": map[string]any{
			"shark_param":      communitySharkParam(),
			"modify_count":     0,
			"book_id":          0,
			"has_aigc_content": false,
			"is_original":      false,
			"score":            0,
			"read_duration":    0,
		},
	}
}

func buildPostCommentLikeBody(commentID string, like bool) map[string]any {
	action := 9
	if like {
		action = 8
	}
	return map[string]any{
		"object_id":    commentID,
		"object_type":  2,
		"action_type":  action,
		"comment_type": 11,
		"aid":          1967,
		"business_param": map[string]any{
			"read_item_cnt":           0,
			"ignore_urge_rule":        false,
			"score":                   0,
			"is_confirm_request":      false,
			"shark_param":             communitySharkParam(),
			"has_aigc_content":        false,
			"video_is_muted":          0,
			"offset":                  0,
			"from_famous_comment_id":  0,
			"support_para_audio_play": false,
			"audio_duration":          0,
			"is_voice_to_text":        0,
		},
	}
}

func buildUserFollowBody(userID string, follow bool) map[string]any {
	action := 0
	if follow {
		action = 1
	}
	return map[string]any{
		"action_type":   action,
		"is_cancelled":  false,
		"relative_id":   userID,
		"relative_type": 2,
	}
}
