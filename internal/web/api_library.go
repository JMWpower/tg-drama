package web

import (
	"errors"
	"net/http"
	"strconv"

	"tgdrama/internal/storage"
)

func (s *Server) handleCover(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的短剧ID")
		return
	}
	// 没有封面（或封面文件已丢）时发占位图并写进磁盘缓存，
	// 不返回 404：列表里每张卡都要有图。
	show, err := s.store.GetShow(id)
	if err != nil {
		show = nil
	}
	s.serveCover(w, r, show, id)
}

// ---- 观看历史 / 收藏 ----

// handleHistory 观看历史：按剧聚合，每部剧只留最近一集
func (s *Server) handleHistory(w http.ResponseWriter, r *http.Request) {
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	list, err := s.store.ListHistory(limit)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []*storage.HistoryItem{}
	}
	writeJSON(w, http.StatusOK, map[string]any{"list": list})
}

// handleSaveHistory 播放器定时上报观看进度
func (s *Server) handleSaveHistory(w http.ResponseWriter, r *http.Request) {
	var body struct {
		EpisodeID int64   `json:"episode_id"`
		Position  float64 `json:"position"`
		Duration  float64 `json:"duration"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil || body.EpisodeID <= 0 {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if _, err := s.store.GetEpisode(body.EpisodeID); err != nil {
		writeError(w, http.StatusNotFound, "剧集不存在")
		return
	}
	if err := s.store.SaveHistory(body.EpisodeID, body.Position, body.Duration); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleDeleteHistory 删除单集观看记录
func (s *Server) handleDeleteHistory(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的剧集ID")
		return
	}
	if err := s.store.DeleteHistory(id); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleClearHistory 清空全部观看记录
func (s *Server) handleClearHistory(w http.ResponseWriter, r *http.Request) {
	if err := s.store.ClearHistory(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleFavorites 收藏列表（收藏页用 /api/shows?fav=1 分页，此接口返回全量用于计数）
func (s *Server) handleFavorites(w http.ResponseWriter, r *http.Request) {
	list, err := s.store.ListFavoriteShows("", 500, 0)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if list == nil {
		list = []*storage.Show{}
	}
	total, _ := s.store.CountFavoriteShows()
	updates, _ := s.store.CountFavoriteUpdates()
	writeJSON(w, http.StatusOK, map[string]any{
		"list": list, "total": total, "updates_total": updates,
	})
}

// handleFavoritesSummary 只要收藏数与更新角标数字，用于首页/播放页刷新徽标。
// 比拉整个收藏列表轻得多（不查剧集、标签）。
func (s *Server) handleFavoritesSummary(w http.ResponseWriter, r *http.Request) {
	total, err := s.store.CountFavoriteShows()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	updates, _ := s.store.CountFavoriteUpdates()
	writeJSON(w, http.StatusOK, map[string]any{"total": total, "updates_total": updates})
}

// handleToggleFavorite 切换收藏状态
func (s *Server) handleToggleFavorite(w http.ResponseWriter, r *http.Request) {
	var body struct {
		ShowID int64 `json:"show_id"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil || body.ShowID <= 0 {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	favorited, err := s.store.ToggleFavorite(body.ShowID)
	if errors.Is(err, storage.ErrShowNotFound) {
		writeError(w, http.StatusNotFound, err.Error())
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	updates, _ := s.store.CountFavoriteUpdates()
	writeJSON(w, http.StatusOK, map[string]any{"favorited": favorited, "updates_total": updates})
}
