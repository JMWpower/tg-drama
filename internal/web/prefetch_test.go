package web

import (
	"net/http"
	"path/filepath"
	"testing"
	"time"

	"tgdrama/internal/storage"
)

func pollUntil(t *testing.T, timeout time.Duration, fn func() bool) bool {
	t.Helper()
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if fn() {
			return true
		}
		time.Sleep(20 * time.Millisecond)
	}
	return fn()
}

func TestNextEpisode(t *testing.T) {
	_, store := newTestServerRaw(t)
	_, ep1, ep2 := seedShow(t, store)
	next, err := store.NextEpisode(ep1)
	if err != nil || next == nil || next.ID != ep2 {
		t.Fatalf("ep1 的下一集应是 ep2，得到 %+v, %v", next, err)
	}
	if _, err := store.NextEpisode(ep2); err == nil {
		t.Fatalf("最后一集应返回 ErrNoRows")
	}
}

// TestPrefetchNext 只取下一集头两块（128KB 头块 + 第一个 1MB 窗口剩余），
// 不把整集拉下来：3MB 的下一集预取后只读 2 次，第 3 块不能进缓存。
func TestPrefetchNext(t *testing.T) {
	srv, store := newTestServerRaw(t)
	srv.SetCacheDir(filepath.Join(t.TempDir(), "cache"))
	showID, ep1, ep2 := seedShow(t, store)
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

	h := srv.Handler()
	code, out := doJSON(t, h, http.MethodPost, "/api/episodes/"+itoa(ep2)+"/prefetch-next", nil)
	if code != http.StatusAccepted {
		t.Fatalf("预取应 202，得到 %d %v", code, out)
	}
	if out["next_episode_id"].(float64) != float64(ep3) {
		t.Fatalf("下一集 ID = %v，期望 %d", out["next_episode_id"], ep3)
	}
	if !pollUntil(t, 5*time.Second, func() bool {
		ep, _ := store.GetEpisode(ep3)
		return srv.isPrefetched(ep)
	}) {
		t.Fatalf("5 秒内下一集头两块应进缓存，底层读取次数 = %d", calls)
	}
	if calls != 2 {
		t.Fatalf("预取应只读 2 块，实际读了 %d 次", calls)
	}
	// 第 3 块（1MB 之后）不能被预取带进来
	lines, _ := store.ListEpisodeLines(ep3)
	src := &lines[0].Segments[0]
	st := &streamState{src: *src}
	if _, ok := srv.cachedBlock(st, 2); ok {
		t.Fatalf("预取不应取第 3 块")
	}

	// 最后一集：没有下一集，返回 200 且 next_episode_id=0
	code, out = doJSON(t, h, http.MethodPost, "/api/episodes/"+itoa(ep3)+"/prefetch-next", nil)
	if code != http.StatusOK || out["next_episode_id"].(float64) != 0 {
		t.Fatalf("最后一集预取 = %d %v", code, out)
	}
	_ = ep1
}

// TestLinesWarmsCurrentEpisode 打开播放页调 lines 接口时，本集头两块
// 应在后台预取进缓存：首帧请求到达时不用再等一次 Telegram 往返。
func TestLinesWarmsCurrentEpisode(t *testing.T) {
	srv, store := newTestServerRaw(t)
	srv.SetCacheDir(filepath.Join(t.TempDir(), "cache"))
	_, ep1, _ := seedShow(t, store)
	lines, _ := store.ListEpisodeLines(ep1)
	src := &lines[0].Segments[0]
	var calls int32
	srv.applyStreamOptions(256*1024, 64)
	srv.fetchChunk = fakeFetcher(&calls, src.FileSize)

	h := srv.Handler()
	code, _ := doJSON(t, h, http.MethodGet, "/api/episodes/"+itoa(ep1)+"/lines", nil)
	if code != http.StatusOK {
		t.Fatalf("lines 应 200，得到 %d", code)
	}
	ep, _ := store.GetEpisode(ep1)
	if !pollUntil(t, 5*time.Second, func() bool { return srv.isPrefetched(ep) }) {
		t.Fatalf("5 秒内本集头两块应进缓存，底层读取次数 = %d", calls)
	}
	if calls != 2 {
		t.Fatalf("预取应只读 2 块，实际读了 %d 次", calls)
	}
}

