package web

import (
	"testing"

	"tgdrama/internal/storage"
)

// 详情接口返回的剧集带 episode_end：前端据此把单视频覆盖多集的集
// 显示成「16/17」合并按钮。
func TestShowDetailMergedEpisode(t *testing.T) {
	h, store := newTestServer(t)
	showID, _, err := store.UpsertShow("死灵法师 我即是天灾", "死灵法师 我即是天灾")
	if err != nil {
		t.Fatal(err)
	}
	ep16, _, err := store.UpsertEpisodeRange(showID, 16, 17)
	if err != nil {
		t.Fatal(err)
	}
	chatID, err := store.UpsertChat(&storage.Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UpsertSource(&storage.Source{
		EpisodeID: ep16, ChatID: chatID, MessageID: 1276,
		FileName: "video.mp4", FileSize: 1 << 20, Mime: "video/mp4",
	}); err != nil {
		t.Fatal(err)
	}

	code, body := doJSON(t, h, "GET", "/api/shows/"+itoa(showID), nil)
	if code != 200 {
		t.Fatalf("GET /api/shows/%d = %d, %v", showID, code, body)
	}
	eps, _ := body["episodes"].([]any)
	if len(eps) != 1 {
		t.Fatalf("episodes = %v，期望 1 个", body["episodes"])
	}
	ep, _ := eps[0].(map[string]any)
	if ep["episode_no"] != float64(16) || ep["episode_end"] != float64(17) {
		t.Fatalf("episode = %v，期望 episode_no=16 episode_end=17", ep)
	}
}
