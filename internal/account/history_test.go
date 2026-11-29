package account

import (
	"encoding/json"
	"testing"
)

// progress 里 read_timestamp 是秒级字符串，read_progress 是万分比；
// 历史条目必须把它换算成 RFC3339 毫秒时间与 0..1 的进度，否则前端排序和进度条都错。
func TestBuildShelfItem(t *testing.T) {
	item := map[string]any{
		"book_name":       "灰蛊小姐，请你尊重星际法",
		"thumb_url":       "https://img.example/a.jpg",
		"abstract":        "简介",
		"creation_status": "1",
		"item_show_title": "第1章 岁月史书",
	}
	progress := map[string]any{
		"book_id":        "1",
		"item_id":        "9",
		"read_progress":  json.Number("2430"),
		"read_timestamp": json.Number("1795981263"),
	}
	got := buildShelfItem("1", item, progress, 0)

	if got["lastReadChapterId"] != "9" {
		t.Fatalf("lastReadChapterId = %v", got["lastReadChapterId"])
	}
	if got["lastReadChapterTitle"] != "第1章 岁月史书" {
		t.Fatalf("lastReadChapterTitle = %v", got["lastReadChapterTitle"])
	}
	if got["progress"] != json.Number("0.243") {
		t.Fatalf("progress = %v", got["progress"])
	}
	if got["updatedAt"] != "2026-11-29T19:41:03.000Z" {
		t.Fatalf("updatedAt = %v", got["updatedAt"])
	}
	// 历史记录没有加入书架时间，addedAt 用阅读时间兜底，不能是 1970 年
	if got["addedAt"] != got["updatedAt"] {
		t.Fatalf("addedAt = %v", got["addedAt"])
	}
	book, _ := got["book"].(map[string]any)
	if book["status"] != "连载中" || book["title"] != "灰蛊小姐，请你尊重星际法" {
		t.Fatalf("book = %v", book)
	}
}

// 缺详情时不能崩，标题留空由上层补；有 addedMs 时优先用它。
func TestBuildShelfItemWithoutDetail(t *testing.T) {
	got := buildShelfItem("2", nil, nil, 1700000000000)
	if got["progress"] != json.Number("0") {
		t.Fatalf("progress = %v", got["progress"])
	}
	if got["lastReadChapterId"] != "" {
		t.Fatalf("lastReadChapterId = %v", got["lastReadChapterId"])
	}
	book, _ := got["book"].(map[string]any)
	if book["status"] != "连载中" {
		t.Fatalf("status = %v", book["status"])
	}
	if got["updatedAt"] != got["addedAt"] {
		t.Fatalf("updatedAt = %v addedAt = %v", got["updatedAt"], got["addedAt"])
	}
}

// creation_status 为 "0" 是已完结（与 App 接口语义一致）。
func TestBuildShelfItemFinished(t *testing.T) {
	got := buildShelfItem("3", map[string]any{"creation_status": "0", "book_name": "十日终焉"}, nil, 0)
	book, _ := got["book"].(map[string]any)
	if book["status"] != "已完结" {
		t.Fatalf("status = %v", book["status"])
	}
}
