package appapi

import (
	"reflect"
	"testing"

	"fanqie-go/internal/fcutil"
)

func narrationTestDoc(index int, id string, paragraphs []string, cueStarts []int64) narrationContentDoc {
	cues := make([]NarrationCue, 0, len(cueStarts))
	for i, start := range cueStarts {
		cues = append(cues, NarrationCue{Para: i, Start: start, End: start + 800})
	}
	return newNarrationContentDoc(index, narrationChapter{id: id, title: id, index: index}, paragraphs, cues)
}

func TestNarrationContentAlignsRenamedPrologueToEpisodeSlice(t *testing.T) {
	body := "北岸灯塔下积着薄雪，守夜人把铜钥匙藏进砖缝，纸灯顺着河面漂向石桥。\n" +
		"少年推开废弃邮局的木门，柜台上的火漆信封还留着余温。\n" +
		"他展开褪色的地图，沿着墨线找到钟楼背后的地下仓库。\n" +
		"钟声敲响三下，远处的渡船熄灭灯火，只剩下潮水拍打码头。"
	episode := narrationTestDoc(10, "audio-001", []string{
		"上一章结尾里的人群已经散去，广场只剩下熄灭的街灯。",
		"第1集，北岸灯塔下积着薄雪，守夜人把铜钥匙塞进砖缝，纸灯顺着河面漂向石桥。",
		"少年推开废弃邮局的木门，柜台上的火漆信封还留着余温。",
		"他展开褪色的地图，沿着墨线找到钟楼背后的地下仓库。",
		"钟声敲响三次，远处的渡船熄灭灯火，只剩下潮水拍打码头。",
		"下一章开始时，王都的钟楼已经换了一批新的守夜人。",
	}, []int64{0, 1000, 3000, 5000, 7000, 9000})
	noise := narrationTestDoc(11, "audio-002", []string{
		"雪原上的商队围着篝火清点货物，领队把一封密信交给戴兜帽的旅人。",
		"黎明之前，山谷里的风声盖过了马蹄，城门守卫仍在等待换班。",
	}, []int64{0, 2000})

	segments, score, ok := alignNarrationContent(body, []narrationContentDoc{episode, noise})
	if !ok || score < narrationContentMinScore {
		t.Fatalf("应高置信匹配到口播稿：score=%v ok=%v", score, ok)
	}
	want := []narrationContentSegment{{AudioItemID: "audio-001", StartMs: 1000, EndMs: 9000}}
	if !reflect.DeepEqual(segments, want) {
		t.Fatalf("切片不符：got=%+v want=%+v", segments, want)
	}
}

func TestNarrationContentAlignsAcrossEpisodeBoundary(t *testing.T) {
	body := "雨停之后，钟楼外墙的裂缝里长出一株细小的银叶草，叶片上还挂着水珠。\n" +
		"守夜人把旧灯罩擦亮，低声说今晚的潮汐会比往常早一个钟头。\n" +
		"少年在码头找到一只无人认领的木箱，箱盖刻着褪色的星形记号。\n" +
		"他把木箱搬到仓库角落，从夹层里取出一张写着北岸灯塔的航图。\n" +
		"远处传来汽笛，河面上的雾慢慢散开，露出一排错落的红瓦屋顶。\n" +
		"守夜人收起铜钥匙，确认门闩落稳，才沿着石阶回到灯火通明的街上。"
	before := narrationTestDoc(32, "audio-032", []string{
		"剑光落在石板上，围观的人群一齐向后退去，谁也不敢出声提醒。",
		"少年握紧盾牌挡住迎面而来的冲击，肩膀仍旧被震得发麻。",
		"尘埃落定以后，广场中央只剩下一截折断的木棒和凌乱的脚印。",
		"雨停之后，钟楼外墙的裂缝里长出一株细小的银叶草，叶片上还挂着水珠。",
		"守夜人把旧灯罩擦亮，低声说今晚的潮汐会比往常早一个钟头。",
		"另一个人收拾好行囊，沿着北门离开了这座刚刚安静下来的城市。",
	}, []int64{0, 1000, 2000, 8000, 10000, 12000})
	after := narrationTestDoc(33, "audio-033", []string{
		"少年在码头找到一只无人认领的木箱，箱盖刻着褪色的星形记号。",
		"他把木箱搬到仓库角落，从夹层里取出一张写着北岸灯塔的航图。",
		"远处传来汽笛，河面上的雾慢慢散开，露出一排错落的红瓦屋顶。",
		"守夜人收起铜钥匙，确认门闩落稳，才沿着石阶回到灯火通明的街上。",
		"第二天的集市照常开张，摊主们谈论着昨夜那场突如其来的大雨。",
	}, []int64{0, 2000, 4000, 6000, 9000})

	segments, score, ok := alignNarrationContent(body, []narrationContentDoc{before, after})
	if !ok || score < narrationContentMinScore {
		t.Fatalf("跨集尾声应匹配：score=%v ok=%v", score, ok)
	}
	want := []narrationContentSegment{
		{AudioItemID: "audio-032", StartMs: 8000},
		{AudioItemID: "audio-033", StartMs: 0, EndMs: 9000},
	}
	if !reflect.DeepEqual(segments, want) {
		t.Fatalf("跨集切片不符：got=%+v want=%+v", segments, want)
	}
}

func TestNarrationContentRejectsAmbiguousOrWeakMatches(t *testing.T) {
	body := "山谷里的石桥被昨夜的大水冲断，守卫把绕行路线写在木牌上，提醒经过的商队放慢脚步。\n" +
		"午后雨势渐小，铁匠重新点起炉火，把打好的马掌整齐摆进靠门的木箱。\n" +
		"村口的信使带回远方的消息，说北岸灯塔已经恢复通航，渡船会在黄昏准时靠岸。"
	paragraphs := []string{
		"山谷里的石桥被昨夜的大水冲断，守卫把绕行路线写在木牌上，提醒路过的商队放慢脚步。",
		"午后雨势渐小，铁匠重新点起炉火，把打好的马掌整齐摆进靠门的木箱。",
		"村口的信使带回远方的消息，说北岸灯塔已经恢复通航，渡船会在黄昏准时靠岸。",
	}
	one := narrationTestDoc(1, "a1", paragraphs, []int64{0, 2000, 4000})
	two := narrationTestDoc(2, "a2", paragraphs, []int64{0, 2000, 4000})
	if _, _, ok := alignNarrationContent(body, []narrationContentDoc{one, two}); ok {
		t.Fatal("两个相同的口播候选不能自行选一个")
	}
	unrelated := narrationTestDoc(3, "a3", []string{
		"边境要塞正在清点冬粮，书记官把每一袋麦子的重量记在册子上。",
		"骑兵队长检查完马具，命令队伍在日落前赶到下一座驿站。",
	}, []int64{0, 2000})
	if _, _, ok := alignNarrationContent(body, []narrationContentDoc{unrelated}); ok {
		t.Fatal("低分内容不能建立映射")
	}
}

func TestNarrationAlignmentCachePersistsAcrossReads(t *testing.T) {
	fcutil.SetRoot(t.TempDir())
	first := narrationAlignmentEntry{
		BookID: "book-1", ItemID: "chapter-1", ABookID: "abook-1",
		Segments: []narrationContentSegment{{AudioItemID: "audio-1", StartMs: 6100, EndMs: 192620}},
		Score:    0.71, UpdatedAt: 100,
	}
	if err := saveNarrationAlignment(first); err != nil {
		t.Fatal(err)
	}
	second := narrationAlignmentEntry{
		BookID: "book-1", ItemID: "chapter-2", ABookID: "abook-1",
		Segments: []narrationContentSegment{
			{AudioItemID: "audio-2", StartMs: 440490},
			{AudioItemID: "audio-3"},
		},
		Score: 0.68, UpdatedAt: 101,
	}
	if err := saveNarrationAlignment(second); err != nil {
		t.Fatal(err)
	}
	got, ok := loadNarrationAlignment("book-1", "chapter-1", "abook-1")
	if !ok || !reflect.DeepEqual(got, first) {
		t.Fatalf("第一条映射重启后应保留：ok=%v got=%+v", ok, got)
	}
	got, ok = loadNarrationAlignment("book-1", "chapter-2", "abook-1")
	if !ok || !reflect.DeepEqual(got, second) {
		t.Fatalf("第二条映射持久化不符：ok=%v got=%+v", ok, got)
	}
	if _, ok := loadNarrationAlignment("../bad", "chapter-1", "abook-1"); ok {
		t.Fatal("非法 book id 不应读缓存")
	}
	if err := saveNarrationAlignment(narrationAlignmentEntry{
		BookID: "book-1", ItemID: "chapter-3", ABookID: "../bad",
		Segments: []narrationContentSegment{{AudioItemID: "audio-1"}},
	}); err == nil {
		t.Fatal("非法 abook id 不应写缓存")
	}
}
