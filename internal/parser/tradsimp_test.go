package parser

import "testing"

// TestNormalizeTraditionalSimplified 繁简归一：同一部剧的繁简写法
// 必须得到同一个聚合键，否则入库会拆成两部剧。
func TestNormalizeTraditionalSimplified(t *testing.T) {
	pairs := [][2]string{
		{"樂園觸手", "乐园触手"},
		{"長夜微光", "长夜微光"},
		{"兒媳覺醒", "儿媳觉醒"},
		{"雙生道侶", "双生道侣"},
		{"韻母攻略", "韵母攻略"},
		{"懸疑", "悬疑"},
		{"劇名", "剧名"},
		{"親愛的", "亲爱的"},
		{"歡樂", "欢乐"},
		{"發財", "发财"},
		// 异体字同样折叠
		{"裏", "里"},
		{"麽", "么"},
		{"牀", "床"},
	}
	for _, p := range pairs {
		if got := Normalize(p[0]); got != Normalize(p[1]) {
			t.Errorf("Normalize(%q)=%q，与简体 %q 的 %q 不一致", p[0], got, p[1], Normalize(p[1]))
		}
	}
	// 简体名本身不受影响
	if got := Normalize("长夜微光"); got != "长夜微光" {
		t.Errorf("简体名被改动：%q", got)
	}
	// 一字多简体字只取首选映射：乾坤/干坤折到同一个键（确定性优先，
	// 显示用的剧名原文不受影响）
	if Normalize("乾坤") != Normalize("干坤") {
		t.Errorf("乾坤与干坤应折到同一键")
	}
}

// TestParseTraditionalSimplified 解析层面：繁简两种 caption
// 解析出相同的 NormName（ShowName 保留原文写法）。
func TestParseTraditionalSimplified(t *testing.T) {
	p := New()
	a, err := p.Parse("《樂園觸手》第1集", "")
	if err != nil {
		t.Fatal(err)
	}
	b, err := p.Parse("《乐园触手》第1集", "")
	if err != nil {
		t.Fatal(err)
	}
	if a.NormName != b.NormName {
		t.Fatalf("繁简解析的 NormName 不一致：%q vs %q", a.NormName, b.NormName)
	}
	if a.EpisodeNo != 1 || b.EpisodeNo != 1 {
		t.Fatalf("集号解析失败：%d vs %d", a.EpisodeNo, b.EpisodeNo)
	}
}

// TestGenreWordTraditional 繁体题材词同样要能被识别为分类词，
// 否则 #懸疑 会被当成剧名建剧。
func TestGenreWordTraditional(t *testing.T) {
	if !IsGenreWord("懸疑") {
		t.Error("繁体「懸疑」应被识别为分类词")
	}
	if !IsGenreWord("甜寵") {
		t.Error("繁体「甜寵」应被识别为分类词")
	}
}
