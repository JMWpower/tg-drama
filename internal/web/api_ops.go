package web

import (
	"net/http"
)

func (s *Server) handleDownloadStatus(w http.ResponseWriter, r *http.Request) {
	if s.svc == nil {
		writeJSON(w, http.StatusOK, map[string]any{"current": "", "done": 0, "failed": 0, "pending": 0, "total": 0})
		return
	}
	writeJSON(w, http.StatusOK, s.svc.Queue().Status())
}

// handleCacheClear 清缓存。
// kind=photos 只清预览图（索引、封面、观看记录都不动，图片会在访问时按需重下）；
// kind=video 清视频块磁盘缓存（边播边落盘的那份，清掉后重播需重新从 Telegram 拉流）；
// 不带 kind 时保留旧行为：清空历史遗留的本地视频缓存。
func (s *Server) handleCacheClear(w http.ResponseWriter, r *http.Request) {
	if r.URL.Query().Get("kind") == "video" {
		if s.disk == nil {
			writeError(w, http.StatusBadRequest, "视频磁盘缓存未启用")
			return
		}
		before, files := s.disk.usageStats()
		s.disk.clear()
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "freed_bytes": before, "freed_files": files,
		})
		return
	}
	if r.URL.Query().Get("kind") == "photos" {
		if s.svc == nil {
			writeError(w, http.StatusServiceUnavailable, "Telegram 客户端未就绪")
			return
		}
		freed, files, err := s.svc.ClearPhotoCache()
		if err != nil {
			writeError(w, http.StatusInternalServerError, err.Error())
			return
		}
		// 转码出来的 WebP 也一起清掉，否则磁盘上还留着一份
		freed += s.ClearWebPCache("photos")
		writeJSON(w, http.StatusOK, map[string]any{
			"ok": true, "freed_bytes": freed, "freed_files": files,
		})
		return
	}
	if err := s.svc.Queue().ClearMediaCache(); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleCacheUsage 缓存占用统计（前端按钮上显示「预览图缓存 xx MB」）
func (s *Server) handleCacheUsage(w http.ResponseWriter, r *http.Request) {
	var size int64
	var files int
	if s.svc != nil {
		size, files = s.svc.PhotoCacheUsage()
	}
	var vBytes int64
	var vFiles int
	if s.disk != nil {
		vBytes, vFiles = s.disk.usageStats()
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"photos_bytes": size, "photos_files": files,
		"video_bytes": vBytes, "video_files": vFiles,
	})
}
