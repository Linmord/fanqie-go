package service

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"

	"fanqie-go/internal/account"
	"fanqie-go/internal/appapi"
	"fanqie-go/internal/fcutil"
)

func mNum(v any) float64 {
	switch t := v.(type) {
	case int:
		return float64(t)
	case int64:
		return float64(t)
	case float32:
		return float64(t)
	default:
		return fcutil.Num(v)
	}
}

func selfUserID() string {
	u, _ := account.GetUser().(map[string]any)
	if u == nil {
		return ""
	}
	return strings.TrimSpace(mFirst(mStr(u["id"]), mStr(u["user_id"]), mStr(u["userId"])))
}

func resolveUserID(userID string) (id string, isSelf bool, err error) {
	id = strings.TrimSpace(userID)
	if id == "" || strings.EqualFold(id, "self") || strings.EqualFold(id, "me") {
		self := selfUserID()
		if self == "" {
			return "", true, errors.New("请先登录番茄账号")
		}
		return self, true, nil
	}
	return id, id == selfUserID(), nil
}

func formatReadDuration(minutes float64, readBookTimeMS float64) string {
	if minutes <= 0 && readBookTimeMS > 0 {
		minutes = readBookTimeMS / 60000
	}
	if minutes <= 0 {
		return ""
	}
	m := int64(math.Round(minutes))
	if m >= 60 {
		h := m / 60
		rem := m % 60
		if rem == 0 {
			return fmt.Sprintf("%d小时", h)
		}
		return fmt.Sprintf("%d小时%d分钟", h, rem)
	}
	return fmt.Sprintf("%d分钟", m)
}

// UserProfile 用户主页公开资料。userId 为空/self 表示当前登录用户。
func (s *Service) UserProfile(userID string) (any, error) {
	uid, isSelf, err := resolveUserID(userID)
	if err != nil {
		return nil, err
	}
	cookie := account.GetCookieHeader()
	info, berr := s.api.UserBasicInfo(uid, cookie)
	if berr != nil || len(info) == 0 {
		// 备用接口：/reading/user/profile/get/v 的 ugc_user。
		fb, ferr := s.api.UserProfileFallback(uid, cookie)
		if ferr != nil {
			if berr != nil {
				return nil, fmt.Errorf("获取用户资料失败: %w", berr)
			}
			return nil, fmt.Errorf("获取用户资料失败: %w", ferr)
		}
		return normalizeUserProfileFallback(uid, isSelf, fb), nil
	}
	return normalizeUserProfile(uid, isSelf, info), nil
}

func normalizeUserProfile(uid string, isSelf bool, x map[string]any) map[string]any {
	readMin := 0.0
	if tag := mMap(x["user_read_time_tag"]); tag != nil {
		readMin = mNum(mFirstAny(tag["read_minute_total"], tag["readMinuteTotal"]))
	}
	readTime := mNum(x["read_book_time"])
	out := map[string]any{
		"userId":           uid,
		"isSelf":           isSelf,
		"nickname":         strings.TrimSpace(mStr(x["user_name"])),
		"avatar":           httpsURLOf(mStr(x["user_avatar"])),
		"signature":        strings.TrimSpace(mStr(x["description"])),
		"gender":           mNum(x["gender"]),
		"isAuthor":         mBool(x["is_author"]),
		"isVip":            mBool(x["is_vip"]),
		"isOfficialCert":   mBool(x["is_official_cert"]),
		"hasMedal":         mBool(x["has_medal"]),
		"readBookCount":    fcutil.NumJSON(mNum(x["read_book_num"])),
		"readDuration":     fcutil.NumJSON(math.Round(readTime)),
		"readDurationText": formatReadDuration(readMin, readTime),
		"followingCount":   fcutil.NumJSON(mNum(x["follow_user_num"])),
		"followerCount":    fcutil.NumJSON(mNum(x["fans_num"])),
		"likedCount":       fcutil.NumJSON(mNum(x["recv_digg_num"])),
		"relationType":     fcutil.NumJSON(mNum(x["relation_type"])),
		"canFollow":        mBool(x["can_follow"]),
		"userType":         fcutil.NumJSON(mNum(x["user_type"])),
		"authorDesc":       strings.TrimSpace(mStr(x["author_desc"])),
		"ugcReadCount":     fcutil.NumJSON(mNum(x["ugc_read_book_count"])),
		"ugcSaviorCount":   fcutil.NumJSON(mNum(x["ugc_savior_comment_count"])),
	}
	if avatar := strings.TrimSpace(mStr(x["expand_user_avatar"])); avatar != "" && mStr(x["user_avatar"]) == "" {
		out["avatar"] = httpsURLOf(avatar)
	}
	return out
}

func normalizeUserProfileFallback(uid string, isSelf bool, u map[string]any) map[string]any {
	base := mMap(u["base_info"])
	if base == nil {
		base = u
	}
	rel := mMap(u["user_relation"])
	tag := mMap(u["user_tag"])
	nickname := mFirst(mStr(base["user_name"]), mStr(base["name"]))
	avatar := httpsURLOf(mFirst(mStr(base["user_avatar"]), mStr(base["avatar"])))
	sig := mFirst(mStr(base["description"]), mStr(base["signature"]))
	out := map[string]any{
		"userId":           uid,
		"isSelf":           isSelf,
		"nickname":         nickname,
		"avatar":           avatar,
		"signature":        sig,
		"gender":           mNum(base["gender"]),
		"isAuthor":         mBool(tag["is_author"]),
		"isVip":            mBool(tag["is_vip"]),
		"isOfficialCert":   mBool(tag["is_official_cert"]),
		"canFollow":        mBool(rel["can_follow"]),
		"readDurationText": "",
	}
	if rel != nil {
		out["followingCount"] = fcutil.NumJSON(mNum(rel["follow_user_num"]))
		out["followerCount"] = fcutil.NumJSON(mNum(rel["fans_num"]))
		out["likedCount"] = fcutil.NumJSON(mNum(rel["recv_digged_count"]))
	}
	return out
}

func httpsURLOf(s string) string {
	s = strings.TrimSpace(s)
	if strings.HasPrefix(s, "http://") {
		return "https://" + strings.TrimPrefix(s, "http://")
	}
	return s
}

type userShelfCursor struct {
	Offset int64 `json:"offset"`
}

// UserBookshelf 用户书架：返回 items（补全书籍标题/封面/作者）+ filters（分类 chips）。
func (s *Service) UserBookshelf(userID, cursor string, count int, tabName string) (any, error) {
	uid, isSelf, err := resolveUserID(userID)
	if err != nil {
		return nil, err
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	var cur userShelfCursor
	if strings.TrimSpace(cursor) != "" {
		if raw, derr := base64.RawURLEncoding.DecodeString(strings.TrimSpace(cursor)); derr == nil {
			_ = json.Unmarshal(raw, &cur)
		}
	}
	cookie := account.GetCookieHeader()
	data, err := s.api.UserBookshelf(uid, cur.Offset, int64(count), tabName, cookie)
	if err != nil {
		return nil, fmt.Errorf("获取用户书架失败: %w", err)
	}
	rawItems := mSlice(data["items"])
	ids := make([]string, 0, len(rawItems))
	for _, raw := range rawItems {
		if it := mMap(raw); it != nil {
			if b := mMap(it["book"]); b != nil {
				if id := strings.TrimSpace(mStr(b["book_id"])); id != "" {
					ids = append(ids, id)
				}
			}
		}
	}
	details := map[string]map[string]any{}
	if len(ids) > 0 {
		if d, derr := s.api.MultiDetail(ids, cookie); derr == nil {
			details = d
		}
	}
	items := make([]any, 0, len(rawItems))
	for _, raw := range rawItems {
		it := mMap(raw)
		if it == nil {
			continue
		}
		b := mMap(it["book"])
		if b == nil {
			continue
		}
		id := strings.TrimSpace(mStr(b["book_id"]))
		if id == "" {
			continue
		}
		detail := details[id]
		src := b
		if detail != nil {
			src = detail
		}
		items = append(items, normalizeShelfBook(id, src, mInt(it["relative_type"])))
	}
	filters := []map[string]any{}
	for _, raw := range mSlice(data["bookshelf_tab"]) {
		t := mMap(raw)
		if t == nil {
			continue
		}
		name := strings.TrimSpace(mStr(t["tab_name"]))
		if name == "" {
			continue
		}
		filters = append(filters, map[string]any{"name": name, "count": fcutil.NumJSON(mNum(t["count"]))})
	}
	total := mInt(data["total"])
	hasMore := mBool(data["has_more"])
	nextOffset := cur.Offset + int64(len(items))
	nextCursor := ""
	if hasMore && int64(len(items)) > 0 {
		if raw, jerr := json.Marshal(userShelfCursor{Offset: nextOffset}); jerr == nil {
			nextCursor = base64.RawURLEncoding.EncodeToString(raw)
		}
	}
	out := map[string]any{
		"items":    items,
		"filters":  filters,
		"total":    fcutil.NumJSON(float64(total)),
		"cursor":   nextCursor,
		"hasMore":  hasMore,
		"userId":   uid,
		"isSelf":   isSelf,
		"selected": strings.TrimSpace(tabName),
	}
	if total == 0 && !isSelf {
		out["reason"] = "对方未公开书架或书架为空"
	}
	return out, nil
}

func normalizeShelfBook(id string, b map[string]any, relativeType int64) map[string]any {
	status := "连载中"
	if mStr(b["creation_status"]) == "0" {
		status = "已完结"
	}
	bookType := strings.TrimSpace(mStr(b["book_type"]))
	typ := "novel"
	if bookType == "1" {
		typ = "audio"
	} else if strings.TrimSpace(mStr(b["genre"])) == "1" {
		typ = "comic"
	}
	out := map[string]any{
		"bookId":    id,
		"id":        id,
		"title":     strings.TrimSpace(mStr(b["book_name"])),
		"author":    strings.TrimSpace(mStr(b["author"])),
		"cover":     httpsURLOf(mFirst(mStr(b["thumb_url"]), mStr(b["cover"]), mStr(b["expand_thumb_url"]))),
		"abstract":  strings.TrimSpace(mFirst(mStr(b["abstract"]), mStr(b["book_abstract_v2"]))),
		"category":  strings.TrimSpace(mStr(b["category"])),
		"status":    status,
		"wordCount": fcutil.NumJSON(mNum(b["word_number"])),
		"readCount": fcutil.NumJSON(mNum(b["read_count"])),
		"type":      typ,
	}
	if strings.EqualFold(bookType, "1") {
		out["audio"] = true
	}
	if score := mNum(b["score"]); score > 0 {
		out["score"] = fcutil.NumJSON(score)
	}
	if relativeType > 0 {
		out["relativeType"] = fcutil.NumJSON(float64(relativeType))
	}
	return out
}

// UserReviews 用户点评列表（复用书评 item 结构 + 书籍信息）。
func (s *Service) UserReviews(userID, cursor string, count int) (any, error) {
	uid, _, err := resolveUserID(userID)
	if err != nil {
		return nil, err
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	v, err := s.api.UserReviews(uid, cursor, int64(count), account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取用户点评失败: %w", err)
	}
	return v, nil
}

// BookReviewLike 书评点赞/取消点赞（写接口）；返回 {liked, likedCount, status}。
func (s *Service) BookReviewLike(bookID, reviewID string, liked bool) (any, error) {
	bookID = strings.TrimSpace(bookID)
	reviewID = strings.TrimSpace(reviewID)
	if bookID == "" || reviewID == "" {
		return nil, errors.New("bookId 与 reviewId 都不能为空")
	}
	res, err := s.api.BookReviewDigg(bookID, reviewID, liked, account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("书评点赞操作失败: %w", err)
	}
	if _, ok := res["likedCount"]; !ok {
		// 上游 digg 响应未带点赞数时，回读书评第一页补全真实计数。
		if page, rerr := s.api.BookReviews(bookID, "", 1, 50, account.GetCookieHeader()); rerr == nil {
			pm, _ := page.(map[string]any)
			for _, raw := range arrOfAny(pm, "items") {
				it, _ := raw.(map[string]any)
				if it == nil || mStr(it["id"]) != reviewID {
					continue
				}
				res["likedCount"] = it["likedCount"]
				if _, has := res["liked"]; !has {
					res["liked"] = it["liked"]
				}
				break
			}
		}
	}
	if _, ok := res["likedCount"]; !ok {
		res["likedCount"] = fcutil.NumJSON(0)
	}
	res["bookId"] = bookID
	res["reviewId"] = reviewID
	return res, nil
}

func arrOfAny(m map[string]any, key string) []any {
	if m == nil {
		return nil
	}
	arr, _ := m[key].([]any)
	return arr
}

// BookReviewReplies 书评回复列表。
func (s *Service) BookReviewReplies(reviewID, cursor string, count int) (any, error) {
	reviewID = strings.TrimSpace(reviewID)
	if reviewID == "" {
		return nil, errors.New("reviewId 不能为空")
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	v, err := s.api.BookReviewReplies(reviewID, cursor, int64(count), account.GetCookieHeader())
	if err != nil {
		return nil, fmt.Errorf("取书评回复失败: %w", err)
	}
	return v, nil
}

// 保证 appapi 包在仅解析场景也被引用（占位避免误删）
var _ = appapi.COMMENT_HOST
