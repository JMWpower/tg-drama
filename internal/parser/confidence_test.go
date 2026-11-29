package parser

import "testing"

func TestNameConfidence(t *testing.T) {
	cases := []struct {
		name                     string
		hasTitle                 bool
		sources, chats, episodes int
		wantLow                  bool // 低于阈值
		wantScore                int  // 为 0 时只断言高低
	}{
		// 有容器/标签证据：单条来源也足够可信。
		{"道之触 合欢宗", true, 1, 1, 1, false, 75},
		{"琼明神女录", true, 2, 1, 7, false, 95},
		// 多方印证：无容器，但 5 来源 + 2 频道 + 3 集。
		{"死灵法师", false, 5, 2, 3, false, 80},
		// 单条来源、无证据、1 集：文件名残片的典型形态。
		{"浮香", false, 1, 1, 1, true, 20},
		// 2 字名、无证据、单来源。
		{"夜勤", false, 1, 1, 1, true, 20},
		// 1 字名：即使有容器证据也只有 40 分。
		{"爱", true, 1, 1, 1, true, 40},
		// 超长口语名（17 字、无垃圾词）：35 分，仍低于阈值。
		{"我把娘俩宠成宝之后又发生了很多事情", false, 1, 1, 1, true, 35},
		// 无汉字单个词：哈希/文件名残片。
		{"Qhwfres4nq4kbtc8", false, 1, 1, 1, true, 0},
		// 带空格的英文名：多方印证后可信。
		{"Squid Game", false, 5, 2, 3, false, 75},
		// 垃圾名/分类词一票否决。
		{"完整版", false, 10, 3, 10, true, 0},
		{"剧情", false, 10, 3, 10, true, 0},
	}
	for _, c := range cases {
		got := NameConfidence(c.name, c.hasTitle, c.sources, c.chats, c.episodes)
		low := got < LowConfidenceThreshold
		if low != c.wantLow {
			t.Errorf("NameConfidence(%q, hasTitle=%v, %d/%d/%d) = %d (low=%v)，期望 low=%v",
				c.name, c.hasTitle, c.sources, c.chats, c.episodes, got, low, c.wantLow)
		}
		if c.wantScore != 0 && got != c.wantScore {
			t.Errorf("NameConfidence(%q) = %d，期望 %d", c.name, got, c.wantScore)
		}
	}
}
