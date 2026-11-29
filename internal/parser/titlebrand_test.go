package parser

import (
	"strings"
	"testing"
)

func firstLine(s string) string {
	if i := strings.Index(s, "\n"); i >= 0 {
		s = s[:i]
	}
	if len(s) > 60 {
		s = s[:60] + "…"
	}
	return s
}

// 真实频道文案（2026-11-27 用 Owen 的库验证发现）：动漫短剧频道用
// 「动漫短剧：剧名 (2026) 第16集，第17集」这种格式发帖，没有《》容器，
// 标题区行首的「动漫短剧：」是分类前缀不是剧名；#红果爆剧 是平台标签，
// 不能当剧名，否则整频道几十部剧会被糊成一部「红果爆剧」。
func TestTitleBrandPrefixAndPlatformTag(t *testing.T) {
	p := New()
	cases := []struct {
		caption string
		want    string
		ep, end int
	}{
		{
			"#动漫短剧 #短剧 #Ai短剧 #漫剧\n\n动漫短剧：死灵法师！我即是天灾 (2026) 第16集，第17集\n\n@DuanJuDM",
			"死灵法师 我即是天灾", 16, 17,
		},
		{
			"👀 动漫短剧：死灵法师！我即是天灾 (2026) 第24集，第25集",
			"死灵法师 我即是天灾", 24, 25,
		},
		{
			"#动漫短剧 #短剧 #Ai短剧 #漫剧 #红果爆剧\n\nAI短剧：风水天师\n\n@DuanJuDM",
			"风水天师", 0, 0,
		},
		{
			"#动漫短剧 #短剧 #Ai短剧 #漫剧 #红果爆剧\n\n动漫短剧：护镖人之无敌镖人，开局护送灭世帝女第二季\n\n@DuanJuDM",
			"护镖人之无敌镖人 开局护送灭世帝女第二季", 0, 0,
		},
		{
			"#动漫短剧 #短剧 #Ai短剧 #漫剧\n\n沙雕漫：#真情千年",
			"真情千年", 0, 0,
		},
		{
			"👀 动漫短剧：穿越八零，我把娘俩宠成宝（合集版）\n\n\n红果短剧热播榜9000万热度\n#动漫短剧 #短剧 #Ai短剧 #漫剧 #红果爆剧\n\n@DuanJuDM",
			"穿越八零 我把娘俩宠成宝", 0, 0,
		},
		{
			"#动漫短剧 #短剧 #Ai短剧 #漫剧\n\n动漫短剧：我转生成了毒液第一季\n\n@DuanJuDM",
			"我转生成了毒液第一季", 0, 0,
		},
	}
	for _, c := range cases {
		got, err := p.Parse(c.caption, "")
		if err != nil {
			t.Errorf("Parse(%q) 返回错误 %v", firstLine(c.caption), err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q) 剧名 = %q，期望 %q", firstLine(c.caption), got.ShowName, c.want)
		}
		if got.EpisodeNo != c.ep || got.EpEnd != c.end {
			t.Errorf("Parse(%q) 集号 = %d-%d，期望 %d-%d", firstLine(c.caption), got.EpisodeNo, got.EpEnd, c.ep, c.end)
		}
		// 「真情千年」本身就是 #标签 定名（标题行只有分类前缀），其余
		// 都应由正文标题定名，不能被平台/分类标签抢走。
		if c.want != "真情千年" && got.FromTag {
			t.Errorf("Parse(%q) 不应靠 #标签 定名（平台/分类标签）", firstLine(c.caption))
		}
	}
	// 【短剧频道】里的「短剧」不是行首厂牌前缀，不能削掉一半。
	if got, err := p.Parse("【短剧频道】龙王赘婿 第23集 高清", ""); err != nil || got.ShowName != "龙王赘婿" {
		t.Errorf("龙王赘婿 解析 = %v, %v，期望「龙王赘婿」", got, err)
	}
}

// 逗号并列的多集声明是一组相册的连续多集，要合并成范围供相册按序号分集。
func TestEpisodeListRange(t *testing.T) {
	p := New()
	cases := []struct {
		caption string
		ep, end int
	}{
		{"《母上攻略》第14集，第15集", 14, 15},
		{"《母上攻略》第1集，第2集，第3集", 1, 3},
		{"《母上攻略》第16、17集", 16, 17},
		{"《母上攻略》第十六集，第十七集", 16, 17},
		{"《母上攻略》第5集", 5, 5},
		// 集号不连续时不合并成范围，取首集。
		{"《母上攻略》第3集，第9集", 3, 3},
	}
	for _, c := range cases {
		got, err := p.Parse(c.caption, "")
		if err != nil {
			t.Errorf("Parse(%q) 返回错误 %v", c.caption, err)
			continue
		}
		if got.EpisodeNo != c.ep || got.EpEnd != c.end {
			t.Errorf("Parse(%q) 集号 = %d-%d，期望 %d-%d", c.caption, got.EpisodeNo, got.EpEnd, c.ep, c.end)
		}
	}
}

// 平台/分类标签不能当剧名：#红果爆剧 是红果短剧平台标签，
// #漫剧/#沙雕漫 是内容分类，#爆剧 是平台营销词。
func TestPlatformTagNotShowName(t *testing.T) {
	for _, tag := range []string{"红果爆剧", "红果短剧", "漫剧", "沙雕漫", "爆剧"} {
		if !isJunkTag(tag) && !IsGenreWord(tag) {
			t.Errorf("标签 %q 应被过滤（平台/分类），不能当剧名", tag)
		}
	}
}
