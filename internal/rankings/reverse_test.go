package rankings

import (
	"testing"
	"time"
)

// 反向匹配：本地低可信度剧名 → 榜单正确名。
func TestMatchBoardTitle(t *testing.T) {
	dir := t.TempDir()
	svc := New(nil, dir, 12*time.Hour, 5*time.Second, nil)
	svc.snap = Snapshot{Boards: []Board{
		{Key: "a", Items: []Item{{Title: "琼明神女录"}, {Title: "死灵法师"}, {Title: "爱情公寓"}, {Title: "有五个姐姐的我 第二季"}}},
		{Key: "b", Items: []Item{{Title: "道之触 合欢宗"}}},
	}}
	cases := []struct {
		name      string
		wantTitle string
		wantScore float64 // 为 0 时只断言是否匹配上
	}{
		// 完整名精确命中。
		{"琼明神女录", "琼明神女录", 1},
		// 归一化后相同（空格/繁简不影响）。
		{"道之触合欢宗", "道之触 合欢宗", 1},
		// 榜单标题带括号装饰：去括号后命中。
		{"道之触 合欢宗", "道之触 合欢宗", 1},
		// 本地名多了「合集」后缀：变体去后缀后命中。
		{"爱情公寓 合集", "爱情公寓", 1},
		// 季数必须对得上：本地「有五个姐姐的我」不能自动认成榜单的第二季。
		// Dice 会给出 0.8（只够做设置页的建议），但低于自动改名的 0.85，
		// 所以 ReevaluateShowNames 不会把它改名，留给用户人工判断。
		{"有五个姐姐的我", "有五个姐姐的我 第二季", 0.8},
		// 模糊：本地少一个字，Dice 0.8（只够做建议，不够自动改名）。
		{"死灵法", "死灵法师", 0.8},
		// 完全不像：不匹配。
		{"不存在的剧名", "", 0},
	}
	for _, c := range cases {
		title, score := svc.MatchBoardTitle(c.name)
		if title != c.wantTitle {
			t.Errorf("MatchBoardTitle(%q) = %q, want %q (score %.2f)", c.name, title, c.wantTitle, score)
		}
		if c.wantScore != 0 && score != c.wantScore {
			t.Errorf("MatchBoardTitle(%q) score = %.2f, want %.2f", c.name, score, c.wantScore)
		}
	}
	// 没有榜单数据时返回空。
	empty := New(nil, t.TempDir(), 12*time.Hour, 5*time.Second, nil)
	if title, score := empty.MatchBoardTitle("琼明神女录"); title != "" || score != 0 {
		t.Errorf("empty boards: got %q %.2f", title, score)
	}
}
