package service

import (
	"errors"
	"fmt"
	"strings"

	"fanqie-go/internal/account"
)

// CommunityTopicSearch 走与 APP 搜索页「社区」tab 完全相同的上游接口
// （/reading/bookapi/search/tab/v，tab_type=4），返回社区话题条目。
// 入参 offset/passback 对应上游分页（cursor 也映射为 passback）。
func (s *Service) CommunityTopicSearch(query string, offset int64, passback string) (any, error) {
	q := strings.TrimSpace(query)
	if q == "" {
		return nil, errors.New("query 不能为空")
	}
	if offset < 0 {
		offset = 0
	}
	res, err := s.SearchTab(q, "community", offset, 0, strings.TrimSpace(passback))
	if err != nil {
		return nil, err
	}
	m, ok := res.(map[string]any)
	if !ok {
		return nil, errors.New("社区话题搜索返回异常")
	}
	items, _ := m["items"].([]any)
	if items == nil {
		items = []any{}
	}
	out := map[string]any{
		"query":       q,
		"tab":         "community",
		"tabType":     4,
		"title":       "社区",
		"items":       items,
		"total":       len(items),
		"hasMore":     mBool(m["hasMore"]),
		"nextOffset":  m["nextOffset"],
		"passback":    mStr(m["passback"]),
		"searchId":    mStr(m["searchId"]),
		"source":      "app-search-tab",
		"selectedTab": m["selectedTabType"],
	}
	return out, nil
}

// PostCommentAdd 发表社区帖子评论。返回归一化评论与上游确认信息。
func (s *Service) PostCommentAdd(postID, bookID, text string) (any, error) {
	postID = strings.TrimSpace(postID)
	text = strings.TrimSpace(text)
	if postID == "" {
		return nil, errors.New("postId 不能为空")
	}
	if text == "" {
		return nil, errors.New("text 不能为空")
	}
	data, err := s.api.CommunityPostCommentAdd(postID, strings.TrimSpace(bookID), text, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("发表评论失败: %w", err)
	}
	var raw map[string]any
	if v := mMap(data["comment_info"]); v != nil {
		raw = v
	} else if v := mMap(data["comment"]); v != nil {
		raw = v
	}
	if raw == nil {
		return nil, errors.New("发表评论失败: 上游未返回评论信息")
	}
	c := parseCommentItem(map[string]any{"comment": raw})
	if c.ID == "" {
		return nil, errors.New("发表评论失败: 上游未确认评论 ID")
	}
	return map[string]any{
		"ok":        true,
		"code":      0,
		"postId":    postID,
		"commentId": c.ID,
		"id":        c.ID,
		"comment":   c,
	}, nil
}

// PostCommentReply 回复某条评论。toReplyID 是楼中楼里被回复的回复 id（可选）。
func (s *Service) PostCommentReply(postID, commentID, toUserID, toReplyID, bookID, text string) (any, error) {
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
		return nil, errors.New("text 不能为空")
	}
	data, err := s.api.CommunityPostCommentReply(postID, commentID, strings.TrimSpace(toUserID), strings.TrimSpace(toReplyID), strings.TrimSpace(bookID), text, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("回复评论失败: %w", err)
	}
	var raw map[string]any
	if v := mMap(data["reply"]); v != nil {
		raw = v
	} else if v := mMap(data["reply_info"]); v != nil {
		raw = v
	}
	if raw == nil {
		return nil, errors.New("回复评论失败: 上游未返回回复信息")
	}
	c := parseCommentItem(map[string]any{"reply": raw})
	if c.ID == "" {
		return nil, errors.New("回复评论失败: 上游未确认回复 ID")
	}
	return map[string]any{
		"ok":        true,
		"code":      0,
		"postId":    postID,
		"commentId": commentID,
		"replyId":   c.ID,
		"id":        c.ID,
		"reply":     c,
		"replyToId": c.ReplyTo,
	}, nil
}

// PostCommentDelete 删除自己的评论或回复（isReply=true 时 data_type=9，否则 4）。
func (s *Service) PostCommentDelete(commentID string, isReply bool, serviceID string) (any, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, errors.New("commentId 不能为空")
	}
	if _, err := s.api.CommunityPostCommentDelete(commentID, isReply, strings.TrimSpace(serviceID), account.GetCookieHeader()); err != nil {
		return nil, fmt.Errorf("删除评论失败: %w", err)
	}
	return map[string]any{
		"ok":        true,
		"code":      0,
		"commentId": commentID,
		"isReply":   isReply,
		"deleted":   true,
	}, nil
}

// PostLike 点赞/取消点赞社区帖子，并在写成功后回读详情确认权威状态。
func (s *Service) PostLike(postID string, like bool) (any, error) {
	postID = strings.TrimSpace(postID)
	if postID == "" {
		return nil, errors.New("postId 不能为空")
	}
	if _, err := s.api.CommunityPostLike(postID, like, account.GetCookieHeader()); err != nil {
		return nil, fmt.Errorf("点赞帖子失败: %w", err)
	}
	out := map[string]any{
		"ok":      true,
		"code":    0,
		"postId":  postID,
		"liked":   like,
		"isLiked": like,
	}
	if res, err := s.PostDetail(postID); err == nil {
		switch d := res.(type) {
		case *PostDetailResult:
			if d != nil {
				out["likeCount"] = d.Post.LikedCount
				out["likedCount"] = d.Post.LikedCount
				out["isLiked"] = d.Post.IsLiked
				out["liked"] = d.Post.Liked
				out["replyCount"] = d.Post.ReplyCount
			}
		case PostDetailResult:
			out["likeCount"] = d.Post.LikedCount
			out["likedCount"] = d.Post.LikedCount
			out["isLiked"] = d.Post.IsLiked
			out["liked"] = d.Post.Liked
			out["replyCount"] = d.Post.ReplyCount
		case map[string]any:
			if pm := mMap(d["post"]); pm != nil {
				out["likeCount"] = pm["likedCount"]
				out["likedCount"] = pm["likedCount"]
				out["isLiked"] = pm["isLiked"]
				out["liked"] = pm["liked"]
			}
		}
	}
	return out, nil
}

// PostCommentLike 点赞/取消点赞评论（上游可能命中风控，错误会原样返回）。
func (s *Service) PostCommentLike(commentID string, like bool) (any, error) {
	commentID = strings.TrimSpace(commentID)
	if commentID == "" {
		return nil, errors.New("commentId 不能为空")
	}
	if _, err := s.api.CommunityPostCommentLike(commentID, like, account.GetCookieHeader()); err != nil {
		return nil, fmt.Errorf("点赞评论失败: %w", err)
	}
	return map[string]any{
		"ok":        true,
		"code":      0,
		"commentId": commentID,
		"liked":     like,
		"isLiked":   like,
	}, nil
}

// UserFollow 关注/取消关注用户。
func (s *Service) UserFollow(userID string, follow bool) (any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("userId 不能为空")
	}
	if _, err := s.api.UGCUserFollow(userID, follow, account.GetCookieHeader()); err != nil {
		return nil, fmt.Errorf("关注用户失败: %w", err)
	}
	return map[string]any{
		"ok":         true,
		"code":       0,
		"userId":     userID,
		"followed":   follow,
		"following":  follow,
		"isFollowed": follow,
	}, nil
}
