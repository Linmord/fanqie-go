package appapi

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestIsDramaInfo(t *testing.T) {
	cases := []struct {
		name string
		m    map[string]any
		want bool
	}{
		{"genre205", map[string]any{"genre": json.Number("205"), "word_number": json.Number("0")}, true},
		{"备案号", map[string]any{"app_record_number": `{"1967":"（番茄）网微剧备字（2026）第1号"}`}, true},
		{"零字第N集", map[string]any{"book_type": json.Number("0"), "word_number": json.Number("0"), "last_chapter_title": "第170集"}, true},
		{"有声书第N集", map[string]any{"book_type": json.Number("1"), "word_number": json.Number("0"), "last_chapter_title": "第3集"}, false},
		{"普通小说", map[string]any{"genre": json.Number("0"), "word_number": json.Number("100000"), "last_chapter_title": "第10章"}, false},
	}
	for _, c := range cases {
		if got := IsDramaInfo(c.m); got != c.want {
			t.Fatalf("%s: IsDramaInfo=%v want %v", c.name, got, c.want)
		}
	}
}

func TestNormalizeBookDrama(t *testing.T) {
	book := NormalizeBook(map[string]any{
		"book_id": "7686055067232783385", "book_name": "短剧", "genre": "205",
		"serial_count": "170", "word_number": "0", "last_chapter_title": "第170集",
		"comic_book_type": "2",
	})
	if book["drama"] != true || book["seriesId"] != "7686055067232783385" {
		t.Fatalf("短剧字段不符：%#v", book)
	}
	if book["episodeCount"] != json.Number("170") {
		t.Fatalf("集数不符：%#v", book["episodeCount"])
	}
	if book["comic"] == true {
		t.Fatalf("短剧不能标漫画：%#v", book)
	}
}

func TestIsDramaLikeDuplicateError(t *testing.T) {
	if !isDramaLikeDuplicateError(errors.New("APP 接口错误 101045：DIGG_DUPLICATE_ADD_ERROR")) {
		t.Fatal("重复点赞错误应被识别")
	}
	if isDramaLikeDuplicateError(errors.New("APP 接口错误 101045：OTHER_ERROR")) {
		t.Fatal("只凭错误码不应吞掉其他 101045 错误")
	}
	if isDramaLikeDuplicateError(nil) {
		t.Fatal("nil 不应判为重复点赞")
	}
}
