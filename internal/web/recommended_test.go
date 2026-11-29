package web

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"tgdrama/internal/rankings"
	"tgdrama/internal/storage"
)

func mkPlayableShowForRecoWeb(t *testing.T, store *storage.DB, chatID int64, name string) int64 {
	t.Helper()
	id, _, err := store.UpsertShow(name, name)
	if err != nil {
		t.Fatalf("upsert %q: %v", name, err)
	}
	ep, _, err := store.UpsertEpisode(id, 1)
	if err != nil {
		t.Fatalf("upsert ep: %v", err)
	}
	if _, _, err := store.UpsertSource(&storage.Source{EpisodeID: ep, ChatID: chatID, MessageID: int(id) * 100, FileName: "a.mp4", FileSize: 100, Mime: "video/mp4"}); err != nil {
		t.Fatalf("upsert source: %v", err)
	}
	return id
}

// 推荐接口：全部榜单去重后按名次排，第 1 名的在最前面；未挂榜单服务时返回空列表。
func TestRankingsRecommendedEndpoint(t *testing.T) {
	srv, store := newTestServerRaw(t)

	// 未挂榜单服务：空列表，不报错
	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/rankings/recommended", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("未挂榜单时应返回 200，实际 %d", rec.Code)
	}
	var empty struct {
		Items []rankings.RecommendedItem `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &empty); err != nil || len(empty.Items) != 0 {
		t.Fatalf("未挂榜单时 items 应为空，实际 %q err=%v", rec.Body.String(), err)
	}

	chatID, err := store.UpsertChat(&storage.Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	jia := mkPlayableShowForRecoWeb(t, store, chatID, "甲")
	yi := mkPlayableShowForRecoWeb(t, store, chatID, "乙")
	bing := mkPlayableShowForRecoWeb(t, store, chatID, "丙")
	ding := mkPlayableShowForRecoWeb(t, store, chatID, "丁")

	// 榜单快照直接落盘：野果榜甲 1 乙 2 丙 3；51 榜乙 1 丁 2 甲 3；黄果榜丙 2
	// （key 必须是榜单服务认识的来源，ensureBoards 会丢掉未知 key 的榜单）
	rankDir := t.TempDir()
	snap := `{"version":1,"updated_at":1700000000,"attempted_at":1700000000,"boards":[
{"key":"yeguo","name":"榜A","site":"a","url":"https://a.example.com/","fetched_at":1700000000,"ok":true,"items":[
{"rank":1,"title":"甲"},{"rank":2,"title":"乙"},{"rank":3,"title":"丙"}]},
{"key":"dj51","name":"榜B","site":"b","url":"https://b.example.com/","fetched_at":1700000000,"ok":true,"items":[
{"rank":1,"title":"乙"},{"rank":2,"title":"丁"},{"rank":3,"title":"甲"}]},
{"key":"huangguo","name":"榜C","site":"c","url":"https://c.example.com/","fetched_at":1700000000,"ok":true,"items":[
{"rank":2,"title":"丙"}]}]}`
	if err := os.WriteFile(filepath.Join(rankDir, "rankings.json"), []byte(snap), 0o644); err != nil {
		t.Fatal(err)
	}
	rs := rankings.New(store, rankDir, 12*time.Hour, 5*time.Second, nil)
	if err := rs.Load(); err != nil {
		t.Fatalf("load rankings: %v", err)
	}
	srv.SetRankings(rs)

	rec = httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/rankings/recommended", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("推荐接口应返回 200，实际 %d: %s", rec.Code, rec.Body.String())
	}
	var got struct {
		Items []rankings.RecommendedItem `json:"items"`
		Total int                        `json:"total"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("解析推荐响应失败: %v", err)
	}
	want := []int64{yi, jia, bing, ding}
	if len(got.Items) != len(want) || got.Total != len(want) {
		t.Fatalf("推荐应有 %d 部，实际 %+v", len(want), got)
	}
	for i, id := range want {
		if got.Items[i].Show == nil || got.Items[i].Show.ID != id {
			t.Fatalf("第 %d 位应是 show %d，实际 %+v", i, id, got.Items[i])
		}
	}
	if got.Items[0].BestRank != 1 || got.Items[0].Boards != 2 {
		t.Fatalf("乙的聚合字段异常: %+v", got.Items[0])
	}
}

// 榜单封面兜底：本地没有封面时，fetchBoardCover 把榜单海报下载回来落盘并记库。
func TestFetchBoardCover(t *testing.T) {
	srv, store := newTestServerRaw(t)

	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82}
	body := append(append([]byte{}, png...), []byte(strings.Repeat("x", 2000))...)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(body)
	}))
	defer ts.Close()

	chatID, err := store.UpsertChat(&storage.Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	jia := mkPlayableShowForRecoWeb(t, store, chatID, "甲")

	rankDir := t.TempDir()
	snap := fmt.Sprintf(`{"version":1,"updated_at":1700000000,"attempted_at":1700000000,"boards":[
{"key":"yeguo","name":"榜A","site":"a","url":"https://a.example.com/","fetched_at":1700000000,"ok":true,"items":[
{"rank":1,"title":"甲","cover":%q}]}]}`, ts.URL+"/a.png")
	if err := os.WriteFile(filepath.Join(rankDir, "rankings.json"), []byte(snap), 0o644); err != nil {
		t.Fatal(err)
	}
	rs := rankings.New(store, rankDir, 12*time.Hour, 5*time.Second, nil)
	if err := rs.Load(); err != nil {
		t.Fatalf("load rankings: %v", err)
	}
	srv.SetRankings(rs)

	srv.fetchBoardCover(jia)
	// 异步下载：轮询等封面落盘并记库
	deadline := time.Now().Add(5 * time.Second)
	for {
		_, cover, err := store.GetShowBrief(jia)
		if err == nil && cover != "" {
			raw, rerr := os.ReadFile(cover)
			if rerr != nil || len(raw) != len(body) {
				t.Fatalf("榜单封面落盘异常: cover=%q len=%d err=%v", cover, len(raw), rerr)
			}
			return
		}
		if time.Now().After(deadline) {
			t.Fatal("5 秒内榜单封面没有下载回来")
		}
		time.Sleep(100 * time.Millisecond)
	}
}
