package storage

import (
	"path/filepath"
	"testing"
)

// seedTwoEpShow 建一部带 2 集 2 来源的可播剧并挂标签。
// 必须是 2 集：单集且无封面的剧会被 ListTags 的「单集无封面」规则排除。
func seedTwoEpShow(t *testing.T, d *DB, name string, tags []string) int64 {
	t.Helper()
	showID := seedNamedShow(t, d, name, tags)
	chatID, err := d.UpsertChat(&Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	epID, _, err := d.UpsertEpisode(showID, 2)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := d.UpsertSource(&Source{
		EpisodeID: epID, ChatID: chatID, MessageID: 2000 + int(showID),
		SegmentIndex: 0, FileName: "test2.mp4", FileSize: 1 << 20,
		Mime: "video/mp4", DownloadStatus: "pending",
	}); err != nil {
		t.Fatal(err)
	}
	return showID
}

// ListTags 缓存：内容没变时直接返回缓存；入库新剧后 VersionTag 变了，
// 下一次必须拿到新标签（缓存失效），而不是一直返回旧结果。
func TestListTagsCacheInvalidates(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	seedTwoEpShow(t, d, "长夜微光", []string{"甜宠"})

	has := func(list []*TagCount, name string) bool {
		for _, tc := range list {
			if tc.Name == name {
				return true
			}
		}
		return false
	}
	first, err := d.ListTags()
	if err != nil || !has(first, "甜宠") {
		t.Fatalf("first ListTags = %v %v, want 甜宠", first, err)
	}
	// 再调一次应走缓存，结果一致
	second, err := d.ListTags()
	if err != nil || len(second) != len(first) {
		t.Fatalf("second ListTags = %d %v, want %d", len(second), err, len(first))
	}
	// 入库带新标签的剧：VersionTag 变了，缓存必须失效
	seedTwoEpShow(t, d, "远山来信", []string{"悬疑"})
	third, err := d.ListTags()
	if err != nil || !has(third, "甜宠") || !has(third, "悬疑") {
		t.Fatalf("after ingest ListTags = %v %v, want 甜宠+悬疑", third, err)
	}
}

// 模糊搜索走轻量候选查询后，一次 IN 查询取完整记录：
// 返回的剧必须带集数（EpCount），不能只有轻量列。
func TestSearchFuzzyReturnsFullRows(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	seedNamedShow(t, d, "长夜微光", []string{"甜宠"})
	// 全拼搜索：精确命中为 0，走模糊路径
	got, err := d.SearchShows("changye", 10)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].Name != "长夜微光" {
		t.Fatalf("fuzzy search = %v, want [长夜微光]", showNames(got))
	}
	if got[0].EpCount != 1 {
		t.Fatalf("fuzzy result EpCount = %d, want 1 (full row expected)", got[0].EpCount)
	}
}
