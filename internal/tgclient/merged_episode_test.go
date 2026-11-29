package tgclient

import (
	"context"
	"path/filepath"
	"testing"

	"tgdrama/internal/config"
	"tgdrama/internal/storage"
)

// 单视频文案写「第16集，第17集」时只建一集（16），末集号记 17：
// 选集里显示一个「16/17」按钮，点播该视频；17 不会单独出现、也不会报缺集。
func TestIngestSingleVideoCommaRangeIsMergedEpisode(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	cfg := config.Default()
	cfg.Data.Dir = dir
	svc, err := New(cfg, db)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	if _, err := db.UpsertChat(&storage.Chat{TgChatID: 7, AccessHash: 1, Name: "动漫短剧", Type: "channel", Enabled: true}); err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	chats, err := db.ListEnabledChats()
	if err != nil || len(chats) != 1 {
		t.Fatalf("list chats: %v %d", err, len(chats))
	}
	c := chats[0]

	msg := videoMessage(1276, "动漫短剧：死灵法师！我即是天灾 (2026) 第16集，第17集", 2001)
	if err := svc.ingestMessage(context.Background(), c, msg, ""); err != nil {
		t.Fatalf("ingest: %v", err)
	}
	// 注意：只有 1 集且无封面的剧会被列表的 singleNoCover 规则摘掉，
	// 用搜索（只要求可播）取它。
	shows, err := db.SearchShows("死灵法师", 10)
	if err != nil || len(shows) != 1 {
		t.Fatalf("search shows: %v %d", err, len(shows))
	}
	if shows[0].Name != "死灵法师 我即是天灾" {
		t.Fatalf("show = %q，期望 死灵法师 我即是天灾", shows[0].Name)
	}
	eps, err := db.ListEpisodes(shows[0].ID)
	if err != nil {
		t.Fatalf("list episodes: %v", err)
	}
	if len(eps) != 1 {
		t.Fatalf("集数 = %d，期望 1（只有 16/17 合并集）", len(eps))
	}
	if eps[0].EpisodeNo != 16 || eps[0].EpisodeEnd != 17 {
		t.Fatalf("集 = %+v，期望 16-17", eps[0])
	}
}
