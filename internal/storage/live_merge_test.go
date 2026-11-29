package storage

import (
	"os"
	"path/filepath"
	"testing"
)

// liveMergeSeed 建两部待合并的剧：源剧 1 集（带收藏与观看记录），
// 目标剧 3 集；两剧名字互相包含，符合合并预检。
func liveMergeSeed(t *testing.T) (*DB, int64, int64) {
	t.Helper()
	dir := t.TempDir()
	d, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	t.Cleanup(func() { d.Close() })
	chatID, err := d.UpsertChat(&Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	fromID, _, err := d.UpsertShow("上门瑜伽老师", "上门瑜伽老师")
	if err != nil {
		t.Fatalf("upsert from show: %v", err)
	}
	ep1, _, err := d.UpsertEpisode(fromID, 1)
	if err != nil {
		t.Fatalf("upsert from ep: %v", err)
	}
	if _, _, err := d.UpsertSource(&Source{EpisodeID: ep1, ChatID: chatID, MessageID: 1, FileName: "a.mp4", FileSize: 100, Mime: "video/mp4"}); err != nil {
		t.Fatalf("upsert from source: %v", err)
	}
	if _, err := d.ToggleFavorite(fromID); err != nil {
		t.Fatalf("favorite from: %v", err)
	}
	if err := d.SaveHistory(ep1, 10, 100); err != nil {
		t.Fatalf("history from: %v", err)
	}
	toID, _, err := d.UpsertShow("上门瑜伽老师 当着我面骑了我老公", "上门瑜伽老师 当着我面骑了我老公")
	if err != nil {
		t.Fatalf("upsert to show: %v", err)
	}
	for _, no := range []int{1, 2, 3} {
		ep, _, err := d.UpsertEpisode(toID, no)
		if err != nil {
			t.Fatalf("upsert to ep %d: %v", no, err)
		}
		if _, _, err := d.UpsertSource(&Source{EpisodeID: ep, ChatID: chatID, MessageID: 100 + no, FileName: "b.mp4", FileSize: 100, Mime: "video/mp4"}); err != nil {
			t.Fatalf("upsert to source %d: %v", no, err)
		}
	}
	return d, fromID, toID
}

func TestLiveMergeShow(t *testing.T) {
	d, fromID, toID := liveMergeSeed(t)
	res, err := d.MergeShow(fromID, toID)
	if err != nil {
		t.Fatalf("MergeShow: %v", err)
	}
	if res.MovedSources != 1 || res.MergedEpisodes != 1 || res.MovedFavorites != 1 || res.MovedHistories != 1 {
		t.Fatalf("merge result = %+v", res)
	}
	if res.Backup == "" {
		t.Fatal("merge should leave a backup")
	}
	if _, err := os.Stat(res.Backup); err != nil {
		t.Fatalf("backup missing: %v", err)
	}
	// 源剧已删，目标剧收下 1-3 集与来源。
	if _, err := d.GetShow(fromID); err == nil {
		t.Fatal("source show not deleted")
	}
	eps, err := d.ListEpisodes(toID)
	if err != nil || len(eps) != 3 {
		t.Fatalf("target episodes = %d, %v", len(eps), err)
	}
	// 别名已记：旧剧名再入库直接归到目标剧，不新建分剧。
	id, inserted, err := d.UpsertShow("上门瑜伽老师", "上门瑜伽老师")
	if err != nil || inserted || id != toID {
		t.Fatalf("UpsertShow(alias) = %d inserted=%v, %v", id, inserted, err)
	}
	aliases, err := d.ListAliases()
	if err != nil || len(aliases) != 1 || aliases[0].TargetShowID != toID {
		t.Fatalf("aliases = %+v, %v", aliases, err)
	}
}

func TestLiveMergeRefusesUnrelated(t *testing.T) {
	d, fromID, toID := liveMergeSeed(t)
	otherID, _, err := d.UpsertShow("完全不同的另一部剧", "完全不同的另一部剧")
	if err != nil {
		t.Fatalf("upsert other: %v", err)
	}
	if _, err := d.MergeShow(fromID, otherID); err == nil {
		t.Fatal("unrelated merge should be refused")
	}
	// 拒绝后两部剧都还在。
	if _, err := d.GetShow(fromID); err != nil {
		t.Fatalf("source show gone after refused merge: %v", err)
	}
	if _, err := d.GetShow(toID); err != nil {
		t.Fatalf("target show gone after refused merge: %v", err)
	}
}

func TestUpsertShowAliasStaleTarget(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	toID, _, err := d.UpsertShow("目标剧", "目标剧")
	if err != nil {
		t.Fatalf("upsert target: %v", err)
	}
	if err := d.SetShowAlias("旧剧名", "旧剧名", toID); err != nil {
		t.Fatalf("set alias: %v", err)
	}
	// 目标剧还在：别名生效。
	if id, inserted, err := d.UpsertShow("旧剧名", "旧剧名"); err != nil || inserted || id != toID {
		t.Fatalf("UpsertShow(alias) = %d inserted=%v, %v", id, inserted, err)
	}
	// 目标剧删了：别名失效，重新建剧。
	if _, err := d.db.Exec(`DELETE FROM shows WHERE id = ?`, toID); err != nil {
		t.Fatalf("delete target: %v", err)
	}
	id, inserted, err := d.UpsertShow("旧剧名", "旧剧名")
	if err != nil || !inserted || id == toID {
		t.Fatalf("UpsertShow(stale alias) = %d inserted=%v, %v", id, inserted, err)
	}
	aliases, _ := d.ListAliases()
	if len(aliases) != 0 {
		t.Fatalf("stale alias not removed: %+v", aliases)
	}
}

func TestFindDuplicateCandidates(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	mk := func(name string, eps int) {
		t.Helper()
		id, _, err := d.UpsertShow(name, name)
		if err != nil {
			t.Fatalf("upsert %q: %v", name, err)
		}
		for i := 1; i <= eps; i++ {
			if _, _, err := d.UpsertEpisode(id, i); err != nil {
				t.Fatalf("upsert ep: %v", err)
			}
		}
	}
	mk("上门瑜伽老师", 1)
	mk("上门瑜伽老师 当着我面骑了我老公", 3)
	mk("有五个姐姐的我", 2)
	mk("有五个姐姐的我 第二季", 2)
	mk("爱情公寓", 5)
	mk("爱情公寓香蕉版本", 2)
	mk("道之触", 1)
	pairs, err := d.FindDuplicateCandidates()
	if err != nil {
		t.Fatalf("FindDuplicateCandidates: %v", err)
	}
	has := func(a, b string) bool {
		for _, p := range pairs {
			if (p.FromName == a && p.ToName == b) || (p.FromName == b && p.ToName == a) {
				return true
			}
		}
		return false
	}
	if !has("上门瑜伽老师", "上门瑜伽老师 当着我面骑了我老公") {
		t.Fatalf("missing prefix pair, pairs = %+v", pairs)
	}
	if has("有五个姐姐的我", "有五个姐姐的我 第二季") {
		t.Fatalf("season pair should be excluded, pairs = %+v", pairs)
	}
	if has("爱情公寓", "爱情公寓香蕉版本") {
		t.Fatalf("version pair should be excluded, pairs = %+v", pairs)
	}
	if len(pairs) != 1 {
		t.Fatalf("pairs = %+v, want exactly 1", pairs)
	}
	// 合并方向：集数少的并进集数多的。
	if pairs[0].FromName != "上门瑜伽老师" || pairs[0].ToName != "上门瑜伽老师 当着我面骑了我老公" {
		t.Fatalf("merge direction wrong: %+v", pairs[0])
	}
}
