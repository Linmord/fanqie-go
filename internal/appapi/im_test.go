package appapi

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestDecodeConversationListJSONEmpty(t *testing.T) {
	raw := []byte(`{"cmd":2006,"sequence_id":1,"status_code":0,"error_desc":"OK","body":{"get_conversation_list_body":{"has_more":false,"next_cursor":0}}}`)
	groups, cursor, hasMore, err := decodeConversationList(raw, 2006)
	if err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if len(groups) != 0 || cursor != "" || hasMore {
		t.Fatalf("want empty result, got groups=%v cursor=%q hasMore=%v", groups, cursor, hasMore)
	}
	if groups == nil {
		t.Fatalf("groups should be non-nil empty slice")
	}
}

func TestDecodeConversationListProtobuf(t *testing.T) {
	var core pbWriter
	core.str(5, "测试群")
	core.str(7, "https://example.com/avatar.png")
	var conv pbWriter
	conv.str(1, "conv-1")
	conv.int64(2, 123456)
	conv.int64(7, 8)
	conv.int64(10, 3)
	conv.msg(50, core.b)

	var listResp pbWriter
	listResp.msg(1, conv.b)
	listResp.boolean(2, true)
	listResp.int64(3, 42)
	var body pbWriter
	body.msg(2006, listResp.b)
	var env pbWriter
	env.int64(1, 2006)
	env.int64(2, 7)
	env.int64(3, 0)
	env.str(4, "OK")
	env.msg(6, body.b)

	groups, cursor, hasMore, err := decodeConversationList(env.b, 2006)
	if err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if len(groups) != 1 {
		t.Fatalf("want 1 group, got %d", len(groups))
	}
	g := groups[0]
	if g.ID != "conv-1" || g.Name != "测试群" || g.Avatar != "https://example.com/avatar.png" {
		t.Fatalf("unexpected group: %+v", g)
	}
	if g.MemberCount != 8 || g.Unread != 3 || g.ShortID != "123456" {
		t.Fatalf("unexpected group fields: %+v", g)
	}
	if cursor != "42" || !hasMore {
		t.Fatalf("unexpected pagination: cursor=%q hasMore=%v", cursor, hasMore)
	}
}

func TestDecodeConversationListJSONError(t *testing.T) {
	raw := []byte(`{"cmd":2006,"status_code":500,"error_desc":"get error","body":{}}`)
	if _, _, _, err := decodeConversationList(raw, 2006); err == nil {
		t.Fatal("expected error for non-zero status_code")
	}
}

func TestDecodeIMResponseJSONEmpty(t *testing.T) {
	raw := []byte(`{"cmd":301,"sequence_id":2,"status_code":0,"error_desc":"OK","body":{"messages_in_conversation_body":{"has_more":false,"next_cursor":0}}}`)
	res, err := decodeIMResponse(raw, 301)
	if err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if res == nil || len(res.Messages) != 0 || res.Cursor != "" || res.HasMore {
		t.Fatalf("want empty result, got %+v", res)
	}
}

func TestDecodeIMResponseProtobuf(t *testing.T) {
	var textMsg pbWriter
	textMsg.int64(3, 9001)
	textMsg.int64(6, 2001)
	textMsg.int64(7, 10086)
	textMsg.str(8, `{"content":[{"text":"你好 "},{"text":"世界"}]}`)
	textMsg.int64(10, 1700000000123)
	textMsg.strMap(16, [][2]string{{"user_name", "小番茄"}, {"user_avatar", "https://example.com/u.png"}})

	var imgMsg pbWriter
	imgMsg.int64(3, 9002)
	imgMsg.int64(6, 2005)
	imgMsg.int64(7, 10087)
	imgMsg.str(8, `{"content":[{"image_data":{"expand_web_url":"https://example.com/img.png"}}]}`)
	imgMsg.int64(10, 1700000001000)

	var sysMsg pbWriter
	sysMsg.int64(3, 9003)
	sysMsg.int64(6, 50002)
	sysMsg.int64(10, 1700000002000)

	var msgResp pbWriter
	msgResp.msg(1, textMsg.b)
	msgResp.msg(1, imgMsg.b)
	msgResp.msg(1, sysMsg.b)
	msgResp.int64(2, 100)
	msgResp.boolean(3, true)
	var body pbWriter
	body.msg(301, msgResp.b)
	var env pbWriter
	env.int64(1, 301)
	env.int64(2, 9)
	env.int64(3, 0)
	env.str(4, "OK")
	env.msg(6, body.b)

	res, err := decodeIMResponse(env.b, 301)
	if err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if len(res.Messages) != 3 || res.Cursor != "100" || !res.HasMore {
		t.Fatalf("unexpected result: %+v", res)
	}
	m := res.Messages[0]
	if m.Type != "text" || m.Text != "你好 世界" || m.ID != "9001" || m.SenderID != "10086" || m.Time != 1700000000 {
		t.Fatalf("unexpected text message: %+v", m)
	}
	if m.SenderName != "小番茄" || m.SenderAvatar != "https://example.com/u.png" {
		t.Fatalf("unexpected sender profile: %+v", m)
	}
	if img := res.Messages[1]; img.Type != "image" || img.ImageURL != "https://example.com/img.png" {
		t.Fatalf("unexpected image message: %+v", img)
	} else if img.SenderName != "用户0087" || img.SenderAvatar != "" {
		t.Fatalf("expected fallback sender for missing profile, got %+v", img)
	}
	if sys := res.Messages[2]; sys.Type != "system" {
		t.Fatalf("unexpected system message: %+v", sys)
	}
}

func TestNormalizeIMContentRelativeImageFallback(t *testing.T) {
	text, imageURL, typ, share := normalizeIMContent(2005, `{"image_data":{"web_uri":"tos-cn-relative"}}`, nil)
	if imageURL != "" {
		t.Fatalf("relative image should not become imageUrl: %q", imageURL)
	}
	if typ != "image" || text != "[图片]" || share != nil {
		t.Fatalf("want readable image fallback, got text=%q type=%q share=%+v", text, typ, share)
	}
}

func TestParseIMEnvelopeRejectsInvalidJSONAndProtoStatus(t *testing.T) {
	if _, err := parseIMEnvelope([]byte("not json"), 301); err == nil {
		t.Fatal("expected error for non-json non-proto input")
	}
	var env pbWriter
	env.int64(1, 301)
	env.int64(3, 403)
	env.str(4, "forbidden")
	if _, err := parseIMEnvelope(env.b, 301); err == nil {
		t.Fatal("expected error for non-zero protobuf status")
	}
}

func TestIMTokenEnvOverride(t *testing.T) {
	t.Setenv("FANQIE_CONFIG_DIR", t.TempDir())
	t.Setenv("FANQIE_IM_TOKEN", "fixture-im-token")
	tok, err := (&AppApi{}).imToken("fixture-cookie")
	if err != nil {
		t.Fatalf("imToken env override: %v", err)
	}
	if tok != "fixture-im-token" {
		t.Fatalf("got token %q", tok)
	}
}

func TestIMTokenFileFallback(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", dir)
	t.Setenv("FANQIE_IM_TOKEN", "")
	if err := os.WriteFile(filepath.Join(dir, "im-token.txt"), []byte("  fixture-file-token\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok, err := (&AppApi{}).imToken("fixture-cookie")
	if err != nil {
		t.Fatalf("imToken file fallback: %v", err)
	}
	if tok != "fixture-file-token" {
		t.Fatalf("got token %q", tok)
	}
}

func TestIMTokenFileIgnoredWhenEmptyOrWhitespace(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", dir)
	t.Setenv("FANQIE_IM_TOKEN", "")
	if err := os.WriteFile(filepath.Join(dir, "im-token.txt"), []byte(" \n\t "), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := (&AppApi{}).imToken(""); err == nil {
		t.Fatal("expected login error for empty cookie after ignoring empty token file")
	}
}

func TestIMTokenEnvPrecedenceOverFile(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("FANQIE_CONFIG_DIR", dir)
	t.Setenv("FANQIE_IM_TOKEN", "fixture-env-token")
	if err := os.WriteFile(filepath.Join(dir, "im-token.txt"), []byte("fixture-file-token"), 0o600); err != nil {
		t.Fatal(err)
	}
	tok, err := (&AppApi{}).imToken("")
	if err != nil {
		t.Fatalf("imToken env precedence: %v", err)
	}
	if tok != "fixture-env-token" {
		t.Fatalf("got token %q", tok)
	}
}

func TestCleanMediaURLHandlesEscapedSlashes(t *testing.T) {
	cases := []string{
		`https:\/\/example.com\/cover.jpg`,
		`https:\\/\\/example.com\\/cover.jpg`,
		`"https:\/\/example.com\/cover.jpg"`,
		`https:\u002f\u002fexample.com\u002fcover.jpg`,
	}
	for _, in := range cases {
		if got := cleanMediaURL(in); got != "https://example.com/cover.jpg" {
			t.Fatalf("cleanMediaURL(%q) = %q", in, got)
		}
	}
	if got := cleanMediaURL("ftp://example.com/a.jpg"); got != "" {
		t.Fatalf("non-http URL should be rejected, got %q", got)
	}
}

func TestNormalizeIMContentBookShare(t *testing.T) {
	raw := `{"user_id":"fixture-uid","content":[{"tp":8,"item_info":{"abstract":"一段匿名简介","author":"匿名作者","book_id":"book-42","book_name":"匿名之书","thumb_url":"https:\\/\\/example.com\\/cover.jpg"}}]}`
	text, imageURL, typ, share := normalizeIMContent(2001, raw, nil)
	if typ != "share" || imageURL != "" || share == nil {
		t.Fatalf("want share message, got text=%q imageURL=%q type=%q share=%+v", text, imageURL, typ, share)
	}
	if share.Title != "匿名之书" || share.BookName != "匿名之书" || share.Abstract != "一段匿名简介" ||
		share.Author != "匿名作者" || share.BookID != "book-42" || share.CoverURL != "https://example.com/cover.jpg" {
		t.Fatalf("unexpected share fields: %+v", share)
	}
	if !strings.Contains(text, "匿名之书") || !strings.Contains(text, "匿名作者") {
		t.Fatalf("want readable summary with book and author, got %q", text)
	}
	if strings.Contains(text, "{") || strings.Contains(text, "item_info") || strings.Contains(text, "thumb_url") {
		t.Fatalf("share text must not leak raw JSON: %q", text)
	}
}

func TestNormalizeIMContentBookShareItemIDAndChapter(t *testing.T) {
	// item_id 为超过 2^53 的 JSON 数值时必须原样保留，不能被 float64 舍入。
	raw := `{"user_id":"fixture-uid","content":[{"tp":8,"item_info":{"abstract":"匿名简介","author":"匿名作者","book_id":"book-42","book_name":"匿名之书","item_id":7723642861450707480,"thumb_url":"https:\\/\\/example.com\\/cover.jpg"}}]}`
	_, _, typ, share := normalizeIMContent(2001, raw, nil)
	if typ != "share" || share == nil {
		t.Fatalf("want share message, got type=%q share=%+v", typ, share)
	}
	if share.ItemID != "7723642861450707480" || share.BookID != "book-42" || share.BookName != "匿名之书" {
		t.Fatalf("unexpected item/item book fields: %+v", share)
	}
	if share.ChapterTitle != "" {
		t.Fatalf("chapterTitle should be empty without chapter_title: %+v", share)
	}

	// chapter_id 优先于 item_id；chapter_title 不覆盖 bookName；奇怪的 url 被跳过并选用合法 jump_url。
	raw = `{"content":[{"tp":8,"item_info":{"book_name":"匿名之书","book_id":900001,"chapter_id":7723642861450707481,"item_id":"ignored-item","chapter_title":"匿名第一章","url":"这不是链接 {x}","jump_url":"https:\\/\\/example.com\\/chapter\\/1"}}]}`
	_, _, typ, share = normalizeIMContent(2001, raw, nil)
	if typ != "share" || share == nil {
		t.Fatalf("want chapter share message, got type=%q share=%+v", typ, share)
	}
	if share.ItemID != "7723642861450707481" || share.ChapterTitle != "匿名第一章" ||
		share.BookName != "匿名之书" || share.BookID != "900001" || share.URL != "https://example.com/chapter/1" {
		t.Fatalf("unexpected chapter share fields: %+v", share)
	}

	// 无 chapter_id/item_id 时保持为空，不影响书卡其他字段。
	raw = `{"content":[{"tp":8,"item_info":{"book_name":"无章节书","author":"匿名作者"}}]}`
	text, _, typ, share := normalizeIMContent(2001, raw, nil)
	if typ != "share" || share == nil || share.ItemID != "" || share.ChapterTitle != "" || share.BookName != "无章节书" {
		t.Fatalf("unexpected no-item share: text=%q type=%q share=%+v", text, typ, share)
	}
	if !strings.Contains(text, "无章节书") || strings.Contains(text, "{") {
		t.Fatalf("unexpected no-item summary: %q", text)
	}

	// JSON 字段名与前端约定一致，itemId 始终输出，chapterTitle 为空时省略。
	b, err := json.Marshal(share)
	if err != nil {
		t.Fatalf("marshal share error: %v", err)
	}
	js := string(b)
	if !strings.Contains(js, `"itemId":""`) || strings.Contains(js, `"chapterTitle"`) {
		t.Fatalf("unexpected share JSON tags: %s", js)
	}
}

func TestNormalizeIMContentShareAlternateKeysAndAbstractFallback(t *testing.T) {
	raw := `{"content":[{"tp":8,"item_info":{"title":"备选书名","author_name":"备选作者","cover_url":"https:\/\/example.com\/alt.jpg","url":"sslocal:\/\/reader\/book\/1"}}]}`
	text, _, typ, share := normalizeIMContent(2001, raw, nil)
	if typ != "share" || share == nil || share.BookName != "备选书名" || share.Author != "备选作者" ||
		share.CoverURL != "https://example.com/alt.jpg" || share.URL != "sslocal://reader/book/1" {
		t.Fatalf("unexpected alternate share: text=%q type=%q share=%+v", text, typ, share)
	}
	if !strings.Contains(text, "备选书名") {
		t.Fatalf("unexpected summary %q", text)
	}

	raw = `{"content":[{"tp":8,"item_info":{"abstract":"只有简介的分享"}}]}`
	text, _, typ, share = normalizeIMContent(2001, raw, nil)
	if typ != "share" || share == nil || text != "只有简介的分享" {
		t.Fatalf("abstract fallback failed: text=%q type=%q share=%+v", text, typ, share)
	}
}

func TestNormalizeIMContentFilesImage(t *testing.T) {
	raw := `{"support_bot_tts":false,"user_id":"fixture-uid","_files":{"media":{"remoteURL":"https:\\/\\/p3-imcloud-sign.byteimg.com\\/fixture\\/chat.jpg","mime":"image\\/jpeg"}}}`
	for _, msgType := range []int64{2001, 2005} {
		text, imageURL, typ, share := normalizeIMContent(msgType, raw, nil)
		if typ != "image" || imageURL != "https://p3-imcloud-sign.byteimg.com/fixture/chat.jpg" || text != "" || share != nil {
			t.Fatalf("msgType %d: got text=%q imageURL=%q type=%q share=%+v", msgType, text, imageURL, typ, share)
		}
		if strings.Contains(text, "{") {
			t.Fatalf("image text leaked raw JSON: %q", text)
		}
	}

	stickerRaw := `{"_files":{"sticker":{"preview_url":"https:\/\/example.com\/sticker.png"}}}`
	text, imageURL, typ, _ := normalizeIMContent(2001, stickerRaw, nil)
	if typ != "sticker" || imageURL != "https://example.com/sticker.png" || text != "" {
		t.Fatalf("sticker parse failed: text=%q imageURL=%q type=%q", text, imageURL, typ)
	}

	noURL := `{"_files":{"media":{"mime":"image/jpeg","uri":"relative-only"}}}`
	text, imageURL, typ, _ = normalizeIMContent(2001, noURL, nil)
	if typ != "image" || imageURL != "" || text != "[图片]" || strings.Contains(text, "{") {
		t.Fatalf("image without URL should give readable fallback: text=%q imageURL=%q type=%q", text, imageURL, typ)
	}
}

func TestNormalizeIMContentUnknownJSONNeverLeaks(t *testing.T) {
	raw := `{"foo":{"secret":"raw-json-should-not-leak"},"content":[{"tp":99,"payload":{"x":1}}]}`
	text, imageURL, typ, share := normalizeIMContent(2001, raw, nil)
	if typ != "unknown" || text != "[暂不支持的消息]" || imageURL != "" || share != nil {
		t.Fatalf("unexpected unknown JSON result: text=%q imageURL=%q type=%q share=%+v", text, imageURL, typ, share)
	}
	if strings.Contains(text, "{") || strings.Contains(text, "secret") || strings.Contains(text, "payload") {
		t.Fatalf("unknown JSON leaked into text: %q", text)
	}

	text, _, typ, _ = normalizeIMContent(2001, `{"broken":`, nil)
	if typ != "unknown" || strings.Contains(text, "{") || text != "[暂不支持的消息]" {
		t.Fatalf("malformed JSON should not leak: text=%q type=%q", text, typ)
	}

	text, _, typ, _ = normalizeIMContent(2001, `{"content":[{"tp":77,"text":"可读摘要"}]}`, nil)
	if typ != "text" || text != "可读摘要" {
		t.Fatalf("unknown rich-text readable field failed: text=%q type=%q", text, typ)
	}
}

func TestNormalizeIMContentTextEntries(t *testing.T) {
	raw := `{"content":[{"tp":0,"text":"第一段"},{"tp":2,"text":"@某人"}]}`
	text, imageURL, typ, share := normalizeIMContent(2001, raw, nil)
	if text != "第一段@某人" || imageURL != "" || typ != "text" || share != nil {
		t.Fatalf("unexpected text entries: text=%q imageURL=%q type=%q share=%+v", text, imageURL, typ, share)
	}
}

func TestFallbackIMSenderName(t *testing.T) {
	cases := map[string]string{
		"":             "",
		"0":            "",
		"123456789":    "用户6789",
		"42":           "用户42",
		"fixture-1234": "用户1234",
	}
	for id, want := range cases {
		if got := fallbackIMSenderName(id); got != want {
			t.Fatalf("fallbackIMSenderName(%q) = %q, want %q", id, got, want)
		}
	}
}

func TestDecodeIMResponseJSONShareImageFallbackAndSort(t *testing.T) {
	raw := []byte(`{"cmd":301,"sequence_id":3,"status_code":0,"error_desc":"OK","body":{"messages_in_conversation_body":{"messages":[
{"server_message_id":"j-late","sender":"fixture-user-1234","message_type":2005,"content":{"_files":{"media":{"remoteURL":"https:\/\/example.com\/j.jpg"}}},"create_time":1700000003},
{"server_message_id":"j-early","sender":"fixture-user-5678","message_type":2001,"content":{"content":[{"tp":8,"item_info":{"book_name":"匿名之书","author":"匿名作者","book_id":"b1","item_id":7723642861450707480}}]},"create_time":1700000001},
{"server_message_id":"j-mid","sender":"fixture-user-9999","message_type":2001,"content":"{\"content\":[{\"text\":\"可读文本\"}]}","create_time":1700000002}
],"next_cursor":77,"has_more":true}}}`)
	res, err := decodeIMResponse(raw, 301)
	if err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if len(res.Messages) != 3 || res.Cursor != "77" || !res.HasMore {
		t.Fatalf("unexpected result: %+v", res)
	}
	if res.Messages[0].ID != "j-early" || res.Messages[1].ID != "j-mid" || res.Messages[2].ID != "j-late" {
		t.Fatalf("messages should be sorted ascending by time: %+v", res.Messages)
	}
	shareMsg := res.Messages[0]
	if shareMsg.Type != "share" || shareMsg.Share == nil || shareMsg.Share.BookName != "匿名之书" || shareMsg.Share.Author != "匿名作者" ||
		shareMsg.Share.BookID != "b1" || shareMsg.Share.ItemID != "7723642861450707480" {
		t.Fatalf("unexpected share message: %+v share=%+v", shareMsg, shareMsg.Share)
	}
	if shareMsg.SenderName != "用户5678" || shareMsg.SenderAvatar != "" {
		t.Fatalf("unexpected share sender fallback: %+v", shareMsg)
	}
	if strings.Contains(shareMsg.Text, "{") {
		t.Fatalf("share text leaked JSON: %q", shareMsg.Text)
	}
	textMsg := res.Messages[1]
	if textMsg.Type != "text" || textMsg.Text != "可读文本" || textMsg.SenderName != "用户9999" {
		t.Fatalf("unexpected text message: %+v", textMsg)
	}
	imgMsg := res.Messages[2]
	if imgMsg.Type != "image" || imgMsg.ImageURL != "https://example.com/j.jpg" || imgMsg.Text != "" || imgMsg.SenderName != "用户1234" {
		t.Fatalf("unexpected image message: %+v", imgMsg)
	}
}

func TestDecodeIMResponseProtobufShareAndDescendingOrder(t *testing.T) {
	var late pbWriter
	late.int64(3, 8103)
	late.int64(6, 2005)
	late.int64(7, 22220003)
	late.str(8, `{"_files":{"media":{"remoteURL":"https:\/\/example.com\/pb.jpg"}}}`)
	late.int64(10, 1700000003)

	var early pbWriter
	early.int64(3, 8101)
	early.int64(6, 2001)
	early.int64(7, 22220001)
	early.str(8, `{"content":[{"tp":8,"item_info":{"book_name":"匿名之书","author":"匿名作者","book_id":"b2","chapter_id":7723642861450707490,"chapter_title":"匿名章节","thumb_url":"https:\/\/example.com\/pb-cover.jpg"}}]}`)
	early.int64(10, 1700000001)

	var mid pbWriter
	mid.int64(3, 8102)
	mid.int64(6, 2001)
	mid.int64(7, 22220002)
	mid.str(8, `{"content":[{"tp":0,"text":"中间消息"}]}`)
	mid.int64(10, 1700000002)

	var msgResp pbWriter
	msgResp.msg(1, late.b)
	msgResp.msg(1, early.b)
	msgResp.msg(1, mid.b)
	var body pbWriter
	body.msg(301, msgResp.b)
	var env pbWriter
	env.int64(1, 301)
	env.int64(2, 10)
	env.int64(3, 0)
	env.str(4, "OK")
	env.msg(6, body.b)

	res, err := decodeIMResponse(env.b, 301)
	if err != nil {
		t.Fatalf("decode error: %v", err)
	}
	if len(res.Messages) != 3 || res.Messages[0].ID != "8101" || res.Messages[1].ID != "8102" || res.Messages[2].ID != "8103" {
		t.Fatalf("want ascending order 8101,8102,8103; got %+v", res.Messages)
	}
	shareMsg := res.Messages[0]
	if shareMsg.Type != "share" || shareMsg.Share == nil || shareMsg.Share.CoverURL != "https://example.com/pb-cover.jpg" || shareMsg.SenderName != "用户0001" ||
		shareMsg.Share.BookID != "b2" || shareMsg.Share.ItemID != "7723642861450707490" || shareMsg.Share.ChapterTitle != "匿名章节" {
		t.Fatalf("unexpected PB share message: %+v share=%+v", shareMsg, shareMsg.Share)
	}
	if strings.Contains(shareMsg.Text, "{") {
		t.Fatalf("PB share text leaked JSON: %q", shareMsg.Text)
	}
	imgMsg := res.Messages[2]
	if imgMsg.Type != "image" || imgMsg.ImageURL != "https://example.com/pb.jpg" || imgMsg.Text != "" || imgMsg.SenderName != "用户0003" {
		t.Fatalf("unexpected PB image message: %+v", imgMsg)
	}
}

func TestParseIMUserInfo(t *testing.T) {
	root := map[string]any{
		"code": 0,
		"data": []any{
			map[string]any{"user_id": "u1", "name": "匿名甲", "avatar_uri": "https://example.com/a.png"},
			map[string]any{"user_id": "u2", "name": "匿名乙"},
			map[string]any{"user_id": "u3"},
		},
	}
	got := parseIMUserInfo(root)
	if len(got) != 2 {
		t.Fatalf("want 2 profiles, got %+v", got)
	}
	if got["u1"].name != "匿名甲" || got["u1"].avatar != "https://example.com/a.png" {
		t.Fatalf("unexpected u1 profile: %+v", got["u1"])
	}
	if got["u2"].name != "匿名乙" || got["u2"].avatar != "" {
		t.Fatalf("unexpected u2 profile: %+v", got["u2"])
	}
	if len(parseIMUserInfo(map[string]any{"data": map[string]any{"list": []any{map[string]any{"user_id": "u4", "name": "匿名丁"}}}})) != 1 {
		t.Fatal("expected map list form to parse")
	}
}

func TestIMUserProfileCachePositiveAndNegative(t *testing.T) {
	now := time.Now()
	a := &AppApi{imUserCache: map[string]imUserCacheEntry{
		"u1": {profile: imUserProfile{name: "缓存甲", avatar: "https://example.com/a.png"}, ok: true, at: now},
		"u2": {ok: false, at: now},
	}}
	got := a.lookupIMUserProfiles("", "conv-1", "conv-1", []string{"u1", "u2"})
	if len(got) != 1 || got["u1"].name != "缓存甲" || got["u1"].avatar != "https://example.com/a.png" {
		t.Fatalf("unexpected cached profiles: %+v", got)
	}
	if _, ok := got["u2"]; ok {
		t.Fatal("negative cache entry must not produce a profile")
	}
}

func TestResolveIMDirection(t *testing.T) {
	if got := resolveIMDirection(0, ""); got != 3 {
		t.Fatalf("default direction = %d, want 3", got)
	}
	if got := resolveIMDirection(0, "12345"); got != 1 {
		t.Fatalf("cursor without direction = %d, want 1", got)
	}
	if got := resolveIMDirection(2, "12345"); got != 2 {
		t.Fatalf("explicit direction should be kept, got %d", got)
	}
	if got := resolveIMDirection(9, ""); got != 3 {
		t.Fatalf("invalid direction should default to 3, got %d", got)
	}
}
