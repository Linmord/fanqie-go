package appapi

import "testing"

func TestParseBookDetail(t *testing.T) {
	m, err := parseBookDetail(`{"code":0,"data":{"book_id":"7020385967047445540","book_name":"田园战歌：神界拓荒录","comic_book_type":"1"}}`, "7020385967047445540")
	if err != nil {
		t.Fatalf("应解析成功: %v", err)
	}
	if m["book_name"] != "田园战歌：神界拓荒录" || m["comic_book_type"] != "1" {
		t.Fatalf("字段不对: %v", m)
	}
	if _, err := parseBookDetail(`{"code":0,"data":{}}`, "x"); err == nil {
		t.Fatalf("空 data 应报错")
	}
}

func TestNormalizeBookFromDetail(t *testing.T) {
	comic := NormalizeBook(map[string]any{
		"book_id": "7020385967047445540", "book_name": "田园战歌：神界拓荒录",
		"book_type": "0", "genre": "1", "genre_type": "110", "comic_book_type": "1",
	})
	if comic["comic"] != true || comic["comicLayout"] != ComicLayoutVertical {
		t.Fatalf("漫画详情应识别 comic/comicLayout: %v", comic)
	}
	if _, ok := comic["audio"]; ok {
		t.Fatalf("漫画不该标 audio: %v", comic)
	}
	audio := NormalizeBook(map[string]any{
		"book_id": "7281195245084691518", "book_name": "十日终焉",
		"book_type": "1", "genre": "4",
	})
	if audio["audio"] != true || audio["comic"] == true {
		t.Fatalf("有声书应标 audio 且不是漫画: %v", audio)
	}
}
