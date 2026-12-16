package appapi

import (
	"encoding/json"
	"testing"
)

func TestMatchNarrationPartsReZero(t *testing.T) {
	audio := []narrationChapter{
		{id: "teaser", title: "000 精彩片花", index: 0},
		{id: "a1", title: "001 开端的终结（一）", index: 1},
		{id: "a2", title: "002 开端的终结（二）", index: 2},
		{id: "b1", title: "011 迟来的反抗（一）", index: 11},
		{id: "b2", title: "012 迟来的反抗（二）", index: 12},
		{id: "c1", title: "018 终结与开始（一）", index: 18},
		{id: "c2", title: "019 终结与开始（二）", index: 19},
		{id: "d1", title: "026 从零开始的异世界生活（一）", index: 26},
		{id: "d2", title: "027 从零开始的异世界生活（二）", index: 27},
	}
	bodyAll := []narrationChapter{
		{id: "volume", title: "01从零开始的异世界生活", index: 0},
		{id: "open1", title: "第一章 开端的终结", index: 4},
		{id: "open2", title: "第三章 终结与开始", index: 6},
		{id: "open3", title: "第五章 从零开始的异世界生活", index: 8},
	}
	for _, tc := range []struct {
		id   string
		want []string
	}{
		{"open1", []string{"a1", "a2"}},
		{"open2", []string{"c1", "c2"}},
		{"open3", []string{"d1", "d2"}},
	} {
		var body narrationChapter
		for _, item := range bodyAll {
			if item.id == tc.id {
				body = item
			}
		}
		hits, ok := matchNarrationParts(body, bodyAll, audio)
		if !ok {
			t.Fatalf("%s 没有匹配到分集音频", tc.id)
		}
		if len(hits) != len(tc.want) {
			t.Fatalf("%s got %+v want ids %v", tc.id, hits, tc.want)
		}
		for i := range hits {
			if hits[i].id != tc.want[i] {
				t.Fatalf("%s[%d]=%s want %s", tc.id, i, hits[i].id, tc.want[i])
			}
		}
	}
}

func TestMatchNarrationPartsRejectsAmbiguity(t *testing.T) {
	audio := []narrationChapter{
		{id: "a1", title: "001 相遇（一）"},
		{id: "a2", title: "002 相遇（二）"},
	}
	body := []narrationChapter{
		{id: "v1", title: "第一章 相遇", index: 1},
		{id: "v2", title: "第一章 相遇", index: 2},
	}
	if hits, ok := matchNarrationParts(body[0], body, audio); ok || len(hits) != 0 {
		t.Fatalf("重复章节标题不应猜测匹配：%+v", hits)
	}
	volume := []narrationChapter{
		{id: "volume", title: "01相遇", index: 0},
		{id: "chapter", title: "第一章 相遇", index: 4},
	}
	if hits, ok := matchNarrationParts(volume[0], volume, audio); ok || len(hits) != 0 {
		t.Fatalf("卷名不应抢占同名正文章节：%+v", hits)
	}
}

func TestNarrationFromCatalogPartsShape(t *testing.T) {
	raw, err := (&AppApi{}).narrationFromCatalogParts([]narrationChapter{
		{id: "part-1", title: "018 终结与开始（一）", index: 18},
		{id: "part-2", title: "019 终结与开始（二）", index: 19},
	})
	if err != nil {
		t.Fatal(err)
	}
	b, _ := json.Marshal(raw)
	var got struct {
		Segments []struct {
			ItemID string `json:"itemId"`
			Title  string `json:"title"`
			Index  int    `json:"index"`
			Points []any  `json:"points"`
		} `json:"segments"`
	}
	if err := json.Unmarshal(b, &got); err != nil {
		t.Fatal(err)
	}
	top := raw
	if top["audioItemId"] != "part-1" {
		t.Fatalf("顶层 audioItemId 应指向首集：%s", b)
	}
	if len(got.Segments) != 2 || got.Segments[0].ItemID != "part-1" || got.Segments[1].ItemID != "part-2" || got.Segments[0].Index != 18 || got.Segments[0].Points == nil {
		t.Fatalf("分集段落契约不完整：%s", b)
	}
}
