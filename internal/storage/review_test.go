package storage

import (
	"path/filepath"
	"testing"
)

// 可信度评估的聚合证据 + 队列 + 改名 + 忽略的存储层行为。
func TestReviewQueueFlow(t *testing.T) {
	dir := t.TempDir()
	d, err := Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()
	chatID, err := d.UpsertChat(&Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	mk := func(name string, eps int, caption string) int64 {
		t.Helper()
		id, _, err := d.UpsertShow(name, name)
		if err != nil {
			t.Fatalf("upsert %q: %v", name, err)
		}
		for i := 1; i <= eps; i++ {
			ep, _, err := d.UpsertEpisode(id, i)
			if err != nil {
				t.Fatalf("upsert ep: %v", err)
			}
			if _, _, err := d.UpsertSource(&Source{EpisodeID: ep, ChatID: chatID, MessageID: int(id)*100 + i, FileName: "a.mp4", FileSize: 100, Mime: "video/mp4", Caption: caption}); err != nil {
				t.Fatalf("upsert source: %v", err)
			}
		}
		return id
	}
	// 浮香楼：3 集 3 来源，文案里有《浮香楼》容器 → 有标题证据。
	// （用 3 集：1 集无封面的剧会被「单集无封面」规则从列表摘掉，与本次测试无关。）
	titledID := mk("浮香楼", 3, "《浮香楼》第1集")
	// 浮香：1 集 1 来源，无容器无标签 → 无标题证据，低可信度。
	lowID := mk("浮香", 1, "")
	// 死灵法师：5 集 5 来源，多方印证 → 高可信度。
	mk("死灵法师", 5, "")

	// 聚合证据：来源/频道/集数一次取回。
	stats, err := d.ListShowNameStats()
	if err != nil {
		t.Fatalf("ListShowNameStats: %v", err)
	}
	byID := map[int64]ShowNameStats{}
	for _, st := range stats {
		byID[st.ShowID] = st
	}
	if got := byID[titledID]; got.Sources != 3 || got.Chats != 1 || got.Episodes != 3 {
		t.Fatalf("titled stats = %+v, want 3/1/3", got)
	}
	if got := byID[lowID]; got.Sources != 1 || got.Episodes != 1 {
		t.Fatalf("low stats = %+v, want 1/1", got)
	}

	// 标题证据：只有文案里有容器的那部。
	titled, err := d.TitleEvidence([]int64{titledID, lowID})
	if err != nil {
		t.Fatalf("TitleEvidence: %v", err)
	}
	if !titled[titledID] || titled[lowID] {
		t.Fatalf("titled = %v, want only %d", titled, titledID)
	}

	// 入队：低可信度剧从列表消失，搜索仍能找到。
	if err := d.SetShowConfidence(lowID, 35, ReviewStatePending); err != nil {
		t.Fatalf("SetShowConfidence: %v", err)
	}
	if n, _ := d.CountReviewQueue(); n != 1 {
		t.Fatalf("queue count = %d, want 1", n)
	}
	list, err := d.ListShows("", "updated", 10, 0)
	if err != nil {
		t.Fatalf("ListShows: %v", err)
	}
	for _, s := range list {
		if s.ID == lowID {
			t.Fatal("pending show should not appear in ListShows")
		}
	}
	if n, _ := d.CountShows(); n != 2 {
		t.Fatalf("CountShows = %d, want 2", n)
	}
	found, err := d.SearchShows("浮香", 10)
	if err != nil {
		t.Fatalf("SearchShows: %v", err)
	}
	seen := false
	for _, s := range found {
		if s.ID == lowID {
			seen = true
		}
	}
	if !seen {
		t.Fatal("pending show should still be searchable")
	}

	// 改名：旧名记别名，之后同名来源直接归到新名下。
	renamed, err := d.RenameShow(lowID, "浮香楼外传")
	if err != nil || !renamed {
		t.Fatalf("RenameShow = %v, %v", renamed, err)
	}
	sh, err := d.GetShow(lowID)
	if err != nil {
		t.Fatalf("GetShow: %v", err)
	}
	if sh.Name != "浮香楼外传" || sh.ReviewState != ReviewStateConfirmed || sh.Confidence != 90 {
		t.Fatalf("renamed show = %+v", sh)
	}
	aliasID, _, err := d.UpsertShow("浮香", "浮香")
	if err != nil {
		t.Fatalf("upsert old name: %v", err)
	}
	if aliasID != lowID {
		t.Fatalf("old name should resolve to renamed show %d, got %d", lowID, aliasID)
	}
	// 新名已是另一部剧：不自动改名。
	if renamed, err := d.RenameShow(lowID, "死灵法师"); err != nil || renamed {
		t.Fatalf("RenameShow to existing = %v, %v", renamed, err)
	}

	// 忽略：判为垃圾后从列表隐藏，且下次重算隐藏时不再被放回。
	// 用 3 集的剧：单集规则拦不住它， guard 不起作用时它会被放回列表。
	dismissID := mk("夜勤", 3, "")
	if err := d.DismissShowReview(dismissID); err != nil {
		t.Fatalf("DismissShowReview: %v", err)
	}
	if _, err := d.RecomputeHiddenShows(); err != nil {
		t.Fatalf("RecomputeHiddenShows: %v", err)
	}
	sh, err = d.GetShow(dismissID)
	if err != nil {
		t.Fatalf("GetShow: %v", err)
	}
	if sh.ReviewState != ReviewStateDismissed {
		t.Fatalf("dismissed show review_state = %q", sh.ReviewState)
	}
	list, err = d.ListShows("", "updated", 10, 0)
	if err != nil {
		t.Fatalf("ListShows: %v", err)
	}
	for _, s := range list {
		if s.ID == dismissID {
			t.Fatal("dismissed show should stay hidden after RecomputeHiddenShows")
		}
	}
}
