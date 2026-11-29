package web

import (
	"net/http"
	"sync/atomic"
	"testing"

	"tgdrama/internal/storage"
)

// TestStreamMidBlockSeekFewRequests 拖动/续播到块中间时：
// 首段 128KB 快启后，同一块的剩余段一次拉完，不再逐段 128KB 切。
// 从块 1 中间（200000）播到块 1 末尾（1048575），共 848576 字节：
// 优化前要 7 次底层读取（1 次快启 + 6 次 128KB），优化后只要 3 次
// （1 次快启 + 1 次首段 + 1 次剩余段）。
func TestStreamMidBlockSeekFewRequests(t *testing.T) {
	srv, store := newTestServerRaw(t)
	showID, _, _ := seedShow(t, store)
	ep3, _, err := store.UpsertEpisode(showID, 3)
	if err != nil {
		t.Fatal(err)
	}
	chatID, err := store.UpsertChat(&storage.Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := store.UpsertSource(&storage.Source{
		EpisodeID: ep3, ChatID: chatID, MessageID: 1002, SegmentIndex: 0,
		FileName: "test.mp4", FileSize: 3 << 20, Mime: "video/mp4", DownloadStatus: "pending",
	}); err != nil {
		t.Fatal(err)
	}
	var calls int32
	srv.applyStreamOptions(256*1024, 64)
	srv.fetchChunk = fakeFetcher(&calls, 3<<20)
	lines, _ := store.ListEpisodeLines(ep3)
	src := &lines[0].Segments[0]

	rec := doStream(t, srv, http.MethodGet, "/api/stream/"+itoa(src.ID), "bytes=200000-1048575")
	if rec.Code != http.StatusPartialContent {
		t.Fatalf("应 206，得到 %d %s", rec.Code, rec.Body.String())
	}
	if rec.Body.Len() != 848576 {
		t.Fatalf("分段长度 = %d，期望 848576", rec.Body.Len())
	}
	if b := rec.Body.Bytes()[0]; b != byte(200000%251) {
		t.Fatalf("分段起始字节 = %d，期望 %d", b, byte(200000%251))
	}
	if got := atomic.LoadInt32(&calls); got > 3 {
		t.Fatalf("块中间起点应最多 3 次底层读取，实际 %d 次", got)
	}
}
