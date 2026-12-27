package appapi

import (
	"os"
	"path/filepath"
	"testing"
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
	}
	if sys := res.Messages[2]; sys.Type != "system" {
		t.Fatalf("unexpected system message: %+v", sys)
	}
}

func TestNormalizeIMContentRelativeImageFallback(t *testing.T) {
	text, imageURL, typ := normalizeIMContent(2005, `{"image_data":{"web_uri":"tos-cn-relative"}}`, nil)
	if imageURL != "" {
		t.Fatalf("relative image should not become imageUrl: %q", imageURL)
	}
	if typ != "image" || text != "tos-cn-relative" {
		t.Fatalf("want raw URI in text with image type, got text=%q type=%q", text, typ)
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
