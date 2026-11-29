package parser

import "testing"

func TestHasAdultMarker(t *testing.T) {
	cases := []struct {
		text string
		want bool
	}{
		{"😝《猎艳神豪系统》第一集 #ai成人短剧 #系统", true},
		{"🌟 EP24-29 #熟女 #ai短剧 #少妇", true},
		{"第99位落跑新娘 #短剧 #擦边短剧 #欧美短剧", true},
		{"《小龙女》 #AI短剧 #AI视频 #小龙女", false},
		{"都市古医仙 (2026) 1-6集 #男频 #短剧", false},
		{"牛郎与朱丽叶 EP第1集 #魔幻 #NTR剧情", true},
		{"魅魔重生 ntr 剧情", true},
		{"", false},
		{" ", false},
		{"幸福彩票店 第3集", false},
		{"性福之家 色情短剧 黄果短剧", true},
	}
	for _, c := range cases {
		if got := HasAdultMarker(c.text); got != c.want {
			t.Errorf("HasAdultMarker(%q) = %v, want %v", c.text, got, c.want)
		}
	}
}

func TestIsAdultChannelName(t *testing.T) {
	cases := []struct {
		name string
		want bool
	}{
		{"AI成人短剧 免费看 【黄果短剧】", true},
		{"性福之家|色情短剧|黄果短剧", true},
		{"Ai短剧大合集【成人版】", true},
		{"AI短剧|黄果短剧|短剧魔改", true}, // 只有品牌词黄果也算
		{"小黄鸭AI短剧｜成人短剧｜黄果短剧｜免费短剧｜黄豆短剧", true},
		{"动漫短剧/漫剧/Ai短剧/Ai漫", false},
		{"AI短剧频道", false},
		{"", false},
	}
	for _, c := range cases {
		if got := IsAdultChannelName(c.name); got != c.want {
			t.Errorf("IsAdultChannelName(%q) = %v, want %v", c.name, got, c.want)
		}
	}
}
