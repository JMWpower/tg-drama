package web

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strconv"
	"time"

	"tgdrama/internal/storage"
	"tgdrama/internal/tgclient"
)

// ---- 媒体库 ----

func (s *Server) handleTags(w http.ResponseWriter, r *http.Request) {
	tags, err := s.store.ListTags()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if tags == nil {
		tags = []*storage.TagCount{}
	}
	writeJSONETag(w, r, quoteETag(s.store.VersionTag()+"-tags"), tags)
}

// handleBootstrap 首屏聚合接口：一份响应返回标签、首屏短剧、收藏数与「继续观看」，
// 把原来 3 个往返（/api/tags + /api/favorites + /api/shows + /api/history）合并成 1 个。
func (s *Server) handleBootstrap(w http.ResponseWriter, r *http.Request) {
	tags, err := s.store.ListTags()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	shows, err := s.store.ListShows("", "", 30, 0)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	total, _ := s.store.CountShows()
	favTotal, _ := s.store.CountFavoriteShows()
	favUpdates, _ := s.store.CountFavoriteUpdates()
	cont, _ := s.store.ListHistory(10)
	if tags == nil {
		tags = []*storage.TagCount{}
	}
	if shows == nil {
		shows = []*storage.Show{}
	}
	if cont == nil {
		cont = []*storage.HistoryItem{}
	}
	writeJSONETag(w, r, quoteETag(s.store.VersionTag()+"-"+s.store.HistoryTag()+"-boot"), map[string]any{
		"tags":             tags,
		"shows":            shows,
		"total":            total,
		"favorite_total":   favTotal,
		"favorite_updates": favUpdates,
		"continue_list":    cont,
		"page":             1,
	})
}

func (s *Server) handleShows(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	page, _ := strconv.Atoi(q.Get("page"))
	if page < 1 {
		page = 1
	}
	const size = 30
	// sortBy："" 自然（最近更新/最近收藏在前），"episodes" 按可播集数倒序
	sortBy := ""
	if q.Get("sort") == "episodes" {
		sortBy = "episodes"
	}
	var (
		shows []*storage.Show
		total int64
		err   error
	)
	if q.Get("fav") == "1" {
		shows, err = s.store.ListFavoriteShows(sortBy, size, (page-1)*size)
		total, _ = s.store.CountFavoriteShows()
	} else {
		shows, err = s.store.ListShows(q.Get("tag"), sortBy, size, (page-1)*size)
		// 总数必须按当前分类统计，前端据此判断是否还有下一页
		total, _ = s.store.CountShowsByTag(q.Get("tag"))
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// 收藏列表带「新增集数」，它依赖观看历史，所以 ETag 要把历史指纹算进来，
	// 否则看完一集后徽标不会消失（列表一直被 304 命中）。
	etag := quoteETag(fmt.Sprintf("%s-shows-%s-%s-%d-%d", s.store.VersionTag(), sortBy, q.Get("tag"), boolInt(q.Get("fav") == "1"), page))
	if q.Get("fav") == "1" {
		etag = quoteETag(fmt.Sprintf("%s-%s-favShows-%s-%d", s.store.VersionTag(), s.store.HistoryTag(), sortBy, page))
	}
	body := map[string]any{
		"list":  shows,
		"total": total,
		"page":  page,
	}
	if q.Get("fav") == "1" {
		// 收藏页的更新角标需要同一份口径的合计，省掉一次额外请求
		updates, _ := s.store.CountFavoriteUpdates()
		body["updates_total"] = updates
	}
	writeJSONETag(w, r, etag, body)
}

func (s *Server) handleShowDetail(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的短剧ID")
		return
	}
	show, err := s.store.GetShow(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "短剧不存在")
		return
	}
	episodes, err := s.store.ListEpisodes(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if episodes == nil {
		episodes = []*storage.Episode{}
	}
	photos, err := s.store.ListShowPhotos(id)
	if err != nil {
		photos = []*storage.ShowPhoto{}
	}
	if photos == nil {
		photos = []*storage.ShowPhoto{}
	}
	// 打开详情页时整页预热：缺图的按频道合并成一次批量取消息，再并发下载。
	// 预览图不再在采集阶段全量下载（那样会白占几百 MB），改成这里按需拉。
	if s.svc != nil && len(photos) > 0 {
		s.svc.RequeueShowPhotos(id)
	}
	// 观看进度（按最近观看倒序），第一条作为「继续播放」
	progress, err := s.store.ListShowProgress(id)
	if err != nil {
		progress = nil
	}
	if progress == nil {
		progress = []*storage.WatchProgress{}
	}
	var resume *storage.WatchProgress
	if len(progress) > 0 {
		resume = progress[0]
	}
	favorited, _ := s.store.IsFavorite(id)
	writeJSON(w, http.StatusOK, map[string]any{
		"show":      show,
		"episodes":  episodes,
		"photos":    photos,
		"favorited": favorited,
		"progress":  progress,
		"continue":  resume,
	})
}

// handleFillEpisodes 详情页发现选集不连贯时，用「#剧名」在全省范围搜索补全缺失的集
func (s *Server) handleFillEpisodes(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的短剧ID")
		return
	}
	show, err := s.store.GetShow(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "短剧不存在")
		return
	}
	episodes, err := s.store.ListEpisodes(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	// force：用户手动点「搜索补全」，即使 1..最大集号之间没有空洞也要去搜
	// （连载中的剧经常是「只同步到第 2 集」，没有洞，自动补全永远不会触发）。
	var body struct {
		Force bool `json:"force"`
	}
	if r.Body != nil {
		_ = decodeJSONBody(w, r, &body)
	}
	force := body.Force || r.URL.Query().Get("force") == "1"
	missing := missingEpisodes(episodes)
	if len(missing) == 0 && !force {
		writeJSON(w, http.StatusOK, map[string]any{"added": 0, "missing": []int{}, "searched": false})
		return
	}
	timeout := 25 * time.Second
	if force {
		timeout = 60 * time.Second
	}
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	added, ferr := s.svc.FillMissingEpisodes(ctx, id, show.Name, force)
	switch {
	case errors.Is(ferr, tgclient.ErrNotAuthorized):
		writeJSON(w, http.StatusOK, map[string]any{"added": 0, "missing": missing, "searched": false, "error": ferr.Error()})
		return
	case errors.Is(ferr, tgclient.ErrFillTooSoon):
		writeJSON(w, http.StatusOK, map[string]any{"added": 0, "missing": missing, "searched": false, "error": ferr.Error()})
		return
	case ferr != nil:
		writeJSON(w, http.StatusBadGateway, map[string]any{"added": added, "missing": missing, "searched": true, "error": ferr.Error()})
		return
	}
	// 补到东西就重新算一遍缺口，前端提示里的「缺 X-Y 集」才是补全之后的真实状态
	if added > 0 {
		if eps, eerr := s.store.ListEpisodes(id); eerr == nil {
			missing = missingEpisodes(eps)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"added": added, "missing": missing, "searched": true})
}

// missingEpisodes 找出 1..最大集号 之间没有可播来源的集号，最多检查到 300 集
func missingEpisodes(episodes []*storage.Episode) []int {
	have := make(map[int]bool, len(episodes))
	max := 0
	for _, e := range episodes {
		if e == nil || e.EpisodeNo <= 0 {
			continue
		}
		have[e.EpisodeNo] = true
		if e.EpisodeNo > max {
			max = e.EpisodeNo
		}
	}
	if max <= 0 || max > 300 {
		return nil
	}
	out := make([]int, 0, 8)
	for i := 1; i <= max; i++ {
		if !have[i] {
			out = append(out, i)
		}
	}
	return out
}

// handlePhoto 提供剧集预览图
func (s *Server) handlePhoto(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的图片ID")
		return
	}
	path, err := s.store.GetShowPhotoPath(id)
	if err != nil {
		// 记录不存在：这个 ID 本来就没有图
		writeError(w, http.StatusNotFound, "图片不存在")
		return
	}
	// 记录还在但本地文件被清理／丢失：先发占位图，同时让后台按需重新下载，
	// 清缓存之后图片会自己长回来，不会永久变成灰块。
	// 占位优先用这部剧的封面（真实画面），没有封面才用剧名首字的 SVG。
	//
	// X-Photo-Ready 告诉前端这一张是不是真图：0=封面/SVG 占位（还没下载好），
	// 1=真图。前端据此在超时后把一直出不来真图的预览图撤掉。
	if path == "" || !fileExists(path) {
		w.Header().Set("X-Photo-Ready", "0")
		if s.svc != nil {
			s.svc.RequeuePhoto(id)
		}
		if s.servePhotoFallback(w, r, id) {
			return
		}
	} else {
		w.Header().Set("X-Photo-Ready", "1")
	}
	// 有记录但缓存还没落到本地（或文件被清掉）时发占位图，前端不会出现破图
	s.servePhoto(w, r, path, id)
}

func (s *Server) handleSearch(w http.ResponseWriter, r *http.Request) {
	keyword := r.URL.Query().Get("q")
	if keyword == "" {
		writeJSON(w, http.StatusOK, map[string]any{"list": []*storage.Show{}})
		return
	}
	shows, err := s.store.SearchShows(keyword, 30)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"list": shows})
}
