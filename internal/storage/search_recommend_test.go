package storage

import (
	"path/filepath"
	"testing"

	"tgdrama/internal/parser"
)

// seedNamedShow 建一部带 1 集 1 来源的可播剧，并挂上标签。
func seedNamedShow(t *testing.T, d *DB, name string, tags []string) int64 {
	t.Helper()
	showID, _, err := d.UpsertShow(name, name)
	if err != nil {
		t.Fatal(err)
	}
	epID, _, err := d.UpsertEpisode(showID, 1)
	if err != nil {
		t.Fatal(err)
	}
	chatID, err := d.UpsertChat(&Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.UpsertSource(&Source{
		EpisodeID: epID, ChatID: chatID, MessageID: 1000 + int(showID),
		SegmentIndex: 0, FileName: "test.mp4", FileSize: 1 << 20,
		Mime: "video/mp4", DownloadStatus: "pending",
	}); err != nil {
		t.Fatal(err)
	}
	if len(tags) > 0 {
		if err := d.AddShowTags(showID, tags); err != nil {
			t.Fatal(err)
		}
	}
	return showID
}

func TestSearchShowsPinyinAndFuzzy(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	seedNamedShow(t, d, "长夜微光", []string{"甜宠"})
	seedNamedShow(t, d, "远山来信", []string{"悬疑"})
	seedNamedShow(t, d, "后悔有妻", []string{"甜宠"})

	has := func(list []*Show, name string) bool {
		for _, s := range list {
			if s.Name == name {
				return true
			}
		}
		return false
	}
	cases := []struct{ q, want string }{
		{"长夜微光", "长夜微光"},    // 原文精确
		{"changye", "长夜微光"}, // 全拼
		{"cywg", "长夜微光"},    // 首字母
		{"cy", "长夜微光"},      // 首字母前缀
		{"长夜微广", "长夜微光"},    // 错一个字
		{"yuanshan", "远山来信"},
		{"houhuiyouqi", "后悔有妻"},
		{"后悔", "后悔有妻"}, // 原文子串
	}
	for _, c := range cases {
		got, err := d.SearchShows(c.q, 10)
		if err != nil {
			t.Fatal(err)
		}
		if !has(got, c.want) {
			t.Errorf("搜 %q 应找到 %q，得到 %v", c.q, c.want, showNames(got))
		}
	}
	// 精确命中排第一：搜全名时第一条就是它
	got, _ := d.SearchShows("长夜微光", 10)
	if len(got) == 0 || got[0].Name != "长夜微光" {
		t.Fatalf("精确搜索第一条 = %v", showNames(got))
	}
	// 查不到的词：空
	got, _ = d.SearchShows("不存在的剧名xyz", 10)
	if len(got) != 0 {
		t.Fatalf("无匹配时应为空，得到 %v", showNames(got))
	}
}

// BenchmarkSearchShowsPinyin 拼音查询的最坏情况：没有精确命中时，
// 要对全部候选剧名逐个算拼音打分。
func BenchmarkSearchShowsPinyin(b *testing.B) {
	d, err := Open(filepath.Join(b.TempDir(), "test.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	seedLargeDB(b, d, 2000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := d.SearchShows("changye", 10); err != nil {
			b.Fatal(err)
		}
	}
}

// TestUpsertShowTraditionalDedup 繁简两种写法的同一部剧入库时
// 应聚合到同一行（Normalize 繁简归一后 norm_name 相同）。
func TestUpsertShowTraditionalDedup(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	id1, _, err := d.UpsertShow("樂園觸手", parser.Normalize("樂園觸手"))
	if err != nil {
		t.Fatal(err)
	}
	id2, _, err := d.UpsertShow("乐园触手", parser.Normalize("乐园触手"))
	if err != nil {
		t.Fatal(err)
	}
	if id1 != id2 {
		t.Fatalf("繁简两种写法应聚合到同一部剧，得到两个 id：%d vs %d", id1, id2)
	}
	var n int
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	if n != 1 {
		t.Fatalf("库里应只有 1 部剧，得到 %d", n)
	}
}

func showNames(list []*Show) []string {
	out := make([]string, 0, len(list))
	for _, s := range list {
		out = append(out, s.Name)
	}
	return out
}
