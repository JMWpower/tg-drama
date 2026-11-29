package parser

import (
	"os"
	"path/filepath"
	"testing"
	"time"
)

// 借鉴 Python 版 tgdrama_all_fastfix207_webhtv.py 的 6 项回归测试。
// 第 1 项：赌博/广告关键词表；第 2 项：热加载 ad_keywords.txt；
// 第 3 项：补漏噪声词；第 4 项：文件重名后缀 (N)；
// 第 5 项：「名字+空格」取剧名；第 6 项：4 位年份不算集号。

func TestBorrowedAdKeywords(t *testing.T) {
	p := New()
	// 广告词从标题里剥掉，剩下的才是剧名。
	for _, c := range []struct{ in, want string }{
		{"某剧 百家乐 第1集", "某剧"},
		{"某剧 开元棋牌 第1集", "某剧"},
		{"某剧 注册送 第1集", "某剧"},
		{"某剧 币圈 第1集", "某剧"},
		{"某剧 加微信 第1集", "某剧"},
		{"某剧 科学上网 第1集", "某剧"},
		{"某剧 bet365 第1集", "某剧"},
	} {
		got, err := p.Parse(c.in, "")
		if err != nil {
			t.Errorf("Parse(%q) err=%v", c.in, err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q) name=%q, want %q", c.in, got.ShowName, c.want)
		}
	}
	// 约炮/彩票是成人短剧的正当题材，不是广告（「大学约炮记」、
	// 「幸福彩票店」是真剧），不能剥、不能杀。
	for _, c := range []struct{ in, want string }{
		{"大学约炮记 第1集", "大学约炮记"},
		{"幸福彩票店 第1集", "幸福彩票店"},
		{"性福彩票店 第1集", "性福彩票店"},
	} {
		got, err := p.Parse(c.in, "")
		if err != nil {
			t.Errorf("Parse(%q) err=%v", c.in, err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q) name=%q, want %q", c.in, got.ShowName, c.want)
		}
	}
	// 整名就是广告词时不建剧。
	for _, in := range []string{"百家乐 第1集", "菠菜 第1集", "太阳城 第1集", "开云 第1集", "亚游 第1集", "彩票 第1集"} {
		if _, err := p.Parse(in, ""); err == nil {
			t.Errorf("Parse(%q) 应该拒绝（广告名），但建剧了", in)
		}
	}
	// #广告标签不能当剧名。
	if !IsJunkShowName("百家乐") {
		t.Error("IsJunkShowName(百家乐) 应为 true")
	}
}

func TestBorrowedAdKeywordsFile(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "ad_keywords.txt")
	if err := os.WriteFile(path, []byte("# 注释行\n\n自定义广告词\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	SetAdKeywordsFile(path)
	defer SetAdKeywordsFile("")
	if !isAdKeyword("某剧 自定义广告词 第1集") {
		t.Error("用户自加词应被识别为广告词")
	}
	if isAdKeyword("某剧 正常词 第1集") {
		t.Error("正常词不应被识别为广告词")
	}
	// 改文件后最多 10 秒生效（测试里等 10 秒太长，改 mtime 后调一次即可
	// 验证：先让检查间隔过期，再改文件）。
	time.Sleep(11 * time.Second)
	if err := os.WriteFile(path, []byte("另一个广告词\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	if !isAdKeyword("某剧 另一个广告词 第1集") {
		t.Error("改文件后新词应被识别为广告词")
	}
	if isAdKeyword("某剧 自定义广告词 第1集") {
		t.Error("改文件后旧词应不再是广告词")
	}
}

func TestBorrowedNoiseWords(t *testing.T) {
	p := New()
	for _, c := range []struct{ in, want string }{
		{"某剧 加长版 第1集", "某剧"},
		{"某剧 切片 第1集", "某剧"},
		{"某剧 带水印 第1集", "某剧"},
		{"某剧 有水印版 第1集", "某剧"},
		{"某剧 持续更新中 第1集", "某剧"},
		{"某剧 全系列完整版 第1集", "某剧"},
		{"某剧 第一部分 第1集", "某剧"},
		{"某剧 第二部分 第1集", "某剧"},
		{"某剧 三部分 第1集", "某剧"},
	} {
		got, err := p.Parse(c.in, "")
		if err != nil {
			t.Errorf("Parse(%q) err=%v", c.in, err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q) name=%q, want %q", c.in, got.ShowName, c.want)
		}
	}
}

func TestBorrowedDupSuffix(t *testing.T) {
	p := New()
	// 文件系统重名后缀 (N)：stripNoiseBrackets 把纯数字括号当噪声去掉。
	for _, c := range []struct {
		caption, file, want string
	}{
		{"漂亮干姐姐 (1) 第1集", "", "漂亮干姐姐"},
		{"妈妈陪儿子高考  (2) 第3集", "", "妈妈陪儿子高考"},
		{"", "漂亮干姐姐 (1).mp4", "漂亮干姐姐"},
		{"漂亮干姐姐（3）第1集", "", "漂亮干姐姐"},
	} {
		got, err := p.Parse(c.caption, c.file)
		if err != nil {
			t.Errorf("Parse(%q,%q) err=%v", c.caption, c.file, err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q,%q) name=%q, want %q", c.caption, c.file, got.ShowName, c.want)
		}
	}
}

func TestBorrowedHeadName(t *testing.T) {
	p := New()
	// 「名字 + 状态/合集词」：取空格前那段。
	for _, c := range []struct{ in, want string }{
		{"某剧 合集", "某剧"},
		{"某剧 完结", "某剧"},
		{"某剧 更新", "某剧"},
		{"某剧 预告", "某剧"},
		{"某剧 正片", "某剧"},
		{"某剧 抢先看", "某剧"},
		{"某剧 高清", "某剧"},
		{"某剧 上", "某剧"},
		{"某剧 12", "某剧"},
	} {
		got, err := p.Parse(c.in, "")
		if err != nil {
			t.Errorf("Parse(%q) err=%v", c.in, err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q) name=%q, want %q", c.in, got.ShowName, c.want)
		}
	}
	// 多词剧名/副标题不受影响（空格后不是标记）。
	for _, c := range []struct{ in, want string }{
		{"斗破 苍穹 第1集", "斗破 苍穹"},
		{"阳光合租屋 暧昧同居 第1集", "阳光合租屋 暧昧同居"},
		{"仙逆2 第1集", "仙逆2"},
	} {
		got, err := p.Parse(c.in, "")
		if err != nil {
			t.Errorf("Parse(%q) err=%v", c.in, err)
			continue
		}
		if got.ShowName != c.want {
			t.Errorf("Parse(%q) name=%q, want %q", c.in, got.ShowName, c.want)
		}
	}
	// headName 本身：4 位年份不触发（2024 是剧名的一部分）。
	if got := headName("仙逆 2024"); got != "" {
		t.Errorf("headName(仙逆 2024)=%q, want 空（4 位年份不是集号）", got)
	}
}

func TestBorrowedFourDigitYear(t *testing.T) {
	p := New()
	// 4 位年份是剧名的一部分，不是集号（validEp≤999 + 数字串<4 位 +
	// reNameLooseNumTail 只剥 1-3 位尾数）。
	for _, c := range []struct {
		in   string
		want string
		ep   int
	}{
		{"仙逆 2024 第1集", "仙逆 2024", 1},
		{"仙逆 2024", "仙逆 2024", 0},
		{"仙逆 2025 第3集", "仙逆 2025", 3},
	} {
		got, err := p.Parse(c.in, "")
		if err != nil {
			t.Errorf("Parse(%q) err=%v", c.in, err)
			continue
		}
		if got.ShowName != c.want || got.EpisodeNo != c.ep {
			t.Errorf("Parse(%q) name=%q ep=%d, want %q/%d", c.in, got.ShowName, got.EpisodeNo, c.want, c.ep)
		}
	}
}
