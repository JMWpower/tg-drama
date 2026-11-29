package parser

import "testing"

// TestSectionCategoryNames 截图里的坏剧名（2026-11-27 用户真机反馈）：
// 频道栏目名/营销前缀成了剧名，或粘在剧名前头。
//   - 「黄果热剧」「黄豆热剧」「香蕉热剧」这类「平台+分类」栏目名；
//   - 「全网首发」这类营销前缀；
//   - 裸版本词「黄果版」单独成剧名。
//
// 修复：行首剥掉栏目/营销前缀；整名就是栏目/版本词时判垃圾名，
// 真剧名在文件名里时用文件名兜底。
func TestSectionCategoryNames(t *testing.T) {
	p := New()
	cases := []struct {
		caption, file, want string
		wantErr             bool
	}{
		// 只有栏目名 + 文件名是真剧名 → 用文件名
		{"黄果热剧", "极品家丁1.mov", "极品家丁", false},
		{"黄豆热剧", "岳母私教课1.mp4", "岳母私教课", false},
		{"香蕉热剧", "章若楠和她的姐妹们1.mp4", "章若楠和她的姐妹们", false},
		{"全网首发", "琼明神女录黄豆版1.mp4", "琼明神女录黄豆版", false},
		{"黄果热更", "御姐攻略1.mp4", "御姐攻略", false},
		// 只有栏目名，文件名也是哈希 → 丢弃，不建「黄果热剧」这种假剧
		{"黄果热剧", "6258103955448931033_md5_4580fe42.mp4", "", true},
		{"黄果版", "xxx1.mp4", "", true},
		{"黄果版 第1集", "xxx1.mp4", "", true},
		// 栏目/营销前缀 + 真剧名 → 剥掉前缀
		{"黄果热剧\n极品家丁 第1集", "极品家丁1.mov", "极品家丁", false},
		{"黄果热剧 极品家丁 第1集", "极品家丁1.mov", "极品家丁", false},
		{"全网首发 琼明神女录 黄豆版 第1集", "", "琼明神女录 黄豆版", false},
		{"黄果新热剧 全村只有我有生育能力 第1集", "", "全村只有我有生育能力", false},
		{"黄果热更剧\n末世男女比例失衡 第1集", "", "末世男女比例失衡", false},
		{"全网首发 黄果热剧 极品家丁 第1集", "", "极品家丁", false},
		// 容器里的真剧名不受影响
		{"热剧《存在感零》EP1-2集", "", "存在感零", false},
		{"火爆热剧《武林外传》EP-1-3集", "", "武林外传", false},
		// 平台版本名是剧身份的一部分（Phase 8），不能误剥
		{"琼明神女录 黄豆版 第1集", "", "琼明神女录 黄豆版", false},
		{"黄豆高中 第1集", "", "黄豆高中", false},
		{"电车之狼 黄果漫剧版 第1集", "", "电车之狼 黄果漫剧版", false},
		// 长真剧名不受影响
		{"东南亚电诈之七星海系列 第1集", "", "东南亚电诈之七星海系列", false},
	}
	for _, c := range cases {
		parsed, err := p.Parse(c.caption, c.file)
		if c.wantErr {
			if err == nil {
				t.Errorf("caption=%q file=%q: 得到剧名 %q，期望解析失败", c.caption, c.file, parsed.ShowName)
			}
			continue
		}
		if err != nil {
			t.Errorf("caption=%q file=%q: 解析失败 %v，期望 %q", c.caption, c.file, err, c.want)
			continue
		}
		if parsed.ShowName != c.want {
			t.Errorf("caption=%q file=%q: 剧名 = %q，期望 %q", c.caption, c.file, parsed.ShowName, c.want)
		}
	}
}

// TestSectionCategoryNameIsJunk 整名是栏目/版本词时判垃圾名。
func TestSectionCategoryNameIsJunk(t *testing.T) {
	junk := []string{
		"黄果热剧", "黄豆热剧", "香蕉热剧", "红果热剧", "黄果热更", "黄果热更剧",
		"黄果新热剧", "热剧", "热更", "新热剧", "黄果版", "黄豆版", "香蕉漫剧版",
		"全网首发", "全网独播",
	}
	for _, n := range junk {
		if !IsJunkShowName(n) {
			t.Errorf("IsJunkShowName(%q) = false，期望 true", n)
		}
	}
	// 真剧名不能误判
	good := []string{
		"琼明神女录 黄豆版", "黄豆高中", "极品家丁", "存在感零",
		"热剧之王", "首发爱情", "黄果",
	}
	for _, n := range good {
		if IsJunkShowName(n) {
			t.Errorf("IsJunkShowName(%q) = true，期望 false", n)
		}
	}
}

// TestFilenameBrands 文件名前缀的厂牌（YTRJ / ojv，两个新频道的文件名
// 都带这种前缀）不是剧名的一部分，要剥掉。
func TestFilenameBrands(t *testing.T) {
	p := New()
	cases := []struct{ caption, file, want string }{
		{"", "YTRJ_制片场规则_第1_3集_简介：屏幕里美丽动人.mov", "制片场规则"},
		{"", "ojv_异世界男妓_瓦尔哈拉神枪馆_第1_3集_简介：拍卖锤还没落下.mov", "异世界男妓 瓦尔哈拉神枪馆"},
		{"", "YTRJ 弱点 第1集.mp4", "弱点"},
	}
	for _, c := range cases {
		parsed, err := p.Parse(c.caption, c.file)
		if err != nil {
			t.Errorf("file=%q: 解析失败 %v，期望 %q", c.file, err, c.want)
			continue
		}
		if parsed.ShowName != c.want {
			t.Errorf("file=%q: 剧名 = %q，期望 %q", c.file, parsed.ShowName, c.want)
		}
	}
}

// TestNumberBrandNames 「2048」/「2048剧集」不是剧名（2026-11-27 用户反馈：
// 每次同步都有新的 2048 视频进库，全被糊进一部叫「2048剧集」的假剧，
// 每更一次多一集）。2048 是出品方/厂牌号（2048原创/AI短剧），
// 「剧集」是栏目词。真剧名带 2048 版本号的不受影响。
func TestNumberBrandNames(t *testing.T) {
	p := New()
	cases := []struct {
		caption, file, want string
		wantErr             bool
	}{
		// 只有厂牌号/栏目名，没有真名 → 丢弃
		{"", "2048 AI短剧 1.mp4", "", true},
		{"", "2048剧集 1.mp4", "", true},
		{"2048剧集", "2048 AI短剧 1.mp4", "", true},
		{"2048剧集 第1集", "", "", true},
		{"2048", "", "", true},
		// 有真名的不受影响：容器/文件名里的真剧名
		{"📱  【家有儿女 魔幻篇】第1-6集", "2048 AI短剧 1.mp4", "家有儿女 魔幻篇", false},
		{"", "2048原创 - 家有儿女魔幻篇 第2集 - AI短剧.mp4", "家有儿女魔幻篇", false},
		{"", "2048原创短剧_温柔的妈妈被我弄哭了_第7集_AI短剧.mp4", "温柔的妈妈被我弄哭了", false},
		// 真剧名带 2048 版本号不受影响
		{"《韵母攻略 2048版》第1-6集", "", "韵母攻略 2048版", false},
		{"韵母攻略 2048版 第1集", "", "韵母攻略 2048版", false},
	}
	for _, c := range cases {
		parsed, err := p.Parse(c.caption, c.file)
		if c.wantErr {
			if err == nil {
				t.Errorf("caption=%q file=%q: 得到剧名 %q，期望解析失败", c.caption, c.file, parsed.ShowName)
			}
			continue
		}
		if err != nil {
			t.Errorf("caption=%q file=%q: 解析失败 %v，期望 %q", c.caption, c.file, err, c.want)
			continue
		}
		if parsed.ShowName != c.want {
			t.Errorf("caption=%q file=%q: 剧名 = %q，期望 %q", c.caption, c.file, parsed.ShowName, c.want)
		}
	}
	for _, n := range []string{"2048", "2048剧集", "2024剧集"} {
		if !IsJunkShowName(n) {
			t.Errorf("IsJunkShowName(%q) = false，期望 true", n)
		}
	}
	if IsJunkShowName("韵母攻略 2048版") {
		t.Errorf("IsJunkShowName 把「韵母攻略 2048版」误判为垃圾名")
	}
}
