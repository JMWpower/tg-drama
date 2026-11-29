package web

import (
	"context"
	"net/http"
	"time"

	"tgdrama/internal/storage"
)

// 下一集预取。
//
// 预取：只取下一集的头两块（块 0 = 128KB 快启头块，块 1 = 补齐第一个
// 1MB 窗口），不整集拉流。头两块进了内存/磁盘缓存，切集时首帧不用
// 再等 Telegram 往返；整集仍按需流式取。预取走同一全局信号量
// （与播放共享最多 streamMaxConcurrent 路并发），正在播放时它只在
// 播放块的间隙里插空，不会和播放抢并发、也不会触发额外限流。

const (
	// prefetchBlocks 预取下一集的块数：头块 + 第一个 1MB 窗口的剩余部分。
	prefetchBlocks = 2
	// prefetchTimeout 单集预取的整体上限。
	prefetchTimeout = 60 * time.Second
)

// nextEpisode 下一集（集号最小的大于当前集的有可播来源的集）。
func (s *Server) nextEpisode(episodeID int64) (*storage.Episode, error) {
	return s.store.NextEpisode(episodeID)
}

// isPrefetched 下一集的头两块是否都已在内存/磁盘缓存里。
func (s *Server) isPrefetched(ep *storage.Episode) bool {
	src, err := s.pickEpisodeSource(ep.ID, 0)
	if err != nil || src == nil || src.FileSize <= 0 {
		return false
	}
	st := &streamState{src: *src}
	for idx := int64(0); idx < prefetchBlocks; idx++ {
		if s.blockLen(idx, src.FileSize) <= 0 {
			break
		}
		if _, ok := s.cachedBlock(st, idx); !ok {
			return false
		}
	}
	return true
}

// prefetchEpisode 在后台取下一集的头两块进缓存。已在取的重复调用直接跳过。
func (s *Server) prefetchEpisode(ctx context.Context, next *storage.Episode) {
	if next == nil {
		return
	}
	if _, loaded := s.prefetching.LoadOrStore(next.ID, struct{}{}); loaded {
		return
	}
	defer s.prefetching.Delete(next.ID)

	if s.isPrefetched(next) {
		return
	}
	src, err := s.pickEpisodeSource(next.ID, 0)
	if err != nil || src == nil || src.FileSize <= 0 {
		return
	}
	st := &streamState{src: *src}
	pctx, cancel := context.WithTimeout(ctx, prefetchTimeout)
	defer cancel()
	for idx := int64(0); idx < prefetchBlocks; idx++ {
		if s.blockLen(idx, src.FileSize) <= 0 {
			break
		}
		if _, err := s.fetchWholeBlock(pctx, st, idx); err != nil {
			return
		}
	}
}

// handlePrefetchNext POST /api/episodes/{id}/prefetch-next：
// 立即返回下一集信息，后台预取头块；已经是最后一集时 next_episode_id=0。
func (s *Server) handlePrefetchNext(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的剧集ID")
		return
	}
	if _, err := s.store.GetEpisode(id); err != nil {
		writeError(w, http.StatusNotFound, "剧集不存在")
		return
	}
	next, err := s.nextEpisode(id)
	if err != nil {
		writeJSON(w, http.StatusOK, map[string]any{
			"next_episode_id": 0, "prefetched": false, "started": false,
		})
		return
	}
	if s.isPrefetched(next) {
		writeJSON(w, http.StatusOK, map[string]any{
			"next_episode_id": next.ID, "next_episode_no": next.EpisodeNo,
			"prefetched": true, "started": false,
		})
		return
	}
	go s.prefetchEpisode(context.Background(), next)
	writeJSON(w, http.StatusAccepted, map[string]any{
		"next_episode_id": next.ID, "next_episode_no": next.EpisodeNo,
		"prefetched": false, "started": true,
	})
}
