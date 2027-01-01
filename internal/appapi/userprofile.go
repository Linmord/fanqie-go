package appapi

import (
	"errors"
	"fmt"
	"strings"

	"fanqie-go/internal/fcutil"
)

// UserBasicInfo 用户主页数据（个人主页 tab / 用户基础信息）。
// 实测 GET /reading/user/basic_info/get/v?user_id= 对自己与他人均返回真实数据。
func (a *AppApi) UserBasicInfo(userID, cookie string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("user_id 不能为空")
	}
	data, err := a.plazaGetJSON("/reading/user/basic_info/get/v", [][2]string{
		{"user_id", userID},
	}, cookie)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 {
		return nil, errors.New("用户信息接口返回空数据")
	}
	return data, nil
}

// UserProfileFallback 备用的用户资料接口（返回 ugc_user 结构），仅在 basic_info 失败时兜底。
func (a *AppApi) UserProfileFallback(userID, cookie string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("user_id 不能为空")
	}
	payload, err := a.plazaGetPayload("/reading/user/profile/get/v", [][2]string{{"user_id", userID}}, cookie)
	if err != nil {
		return nil, err
	}
	if u := asMap(at(payload, "data", "ugc_user")); u != nil {
		return u, nil
	}
	return nil, errors.New("用户资料接口返回空数据")
}

// UserBookshelf 用户书架（公开/自己的书架列表 + 分类 chips）。
// GET /reading/ugc/person/bookshelf/v?user_id=&offset=&count=&tab_name=。
func (a *AppApi) UserBookshelf(userID string, offset, count int64, tabName, cookie string) (map[string]any, error) {
	userID = strings.TrimSpace(userID)
	if userID == "" {
		return nil, errors.New("user_id 不能为空")
	}
	if offset < 0 {
		offset = 0
	}
	if count <= 0 {
		count = 20
	}
	if count > 50 {
		count = 50
	}
	extra := [][2]string{
		{"user_id", userID},
		{"offset", fmt.Sprint(offset)},
		{"count", fmt.Sprint(count)},
	}
	if tab := strings.TrimSpace(tabName); tab != "" {
		extra = append(extra, [2]string{"tab_name", tab})
	}
	data, err := a.plazaGetJSON("/reading/ugc/person/bookshelf/v", extra, cookie)
	if err != nil {
		return nil, err
	}
	return data, nil
}

// MultiDetail 批量取书籍详情（用于书架条目补全标题/封面/作者）。
// GET /reading/bookapi/multi-detail/v?book_id=a,b&from=2&book_type=0，data 为对象数组。
func (a *AppApi) MultiDetail(bookIDs []string, cookie string) (map[string]map[string]any, error) {
	ids := make([]string, 0, len(bookIDs))
	seen := map[string]bool{}
	for _, id := range bookIDs {
		id = strings.TrimSpace(id)
		if id == "" || seen[id] {
			continue
		}
		seen[id] = true
		ids = append(ids, id)
	}
	if len(ids) == 0 {
		return map[string]map[string]any{}, nil
	}
	payload, err := a.plazaGetPayload("/reading/bookapi/multi-detail/v", [][2]string{
		{"book_id", strings.Join(ids, ",")},
		{"from", "2"},
		{"book_type", "0"},
	}, cookie)
	if err != nil {
		return nil, err
	}
	out := map[string]map[string]any{}
	for _, raw := range arrAt(payload, "data") {
		m, _ := raw.(map[string]any)
		if m == nil {
			continue
		}
		id := strings.TrimSpace(fcutil.StrOf(m["book_id"]))
		if id != "" {
			out[id] = m
		}
	}
	return out, nil
}
