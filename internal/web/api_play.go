package web

import (
	"context"
	"errors"
	"log"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"tgdrama/internal/storage"
	"tgdrama/internal/tgclient"
)

func (s *Server) handleEpisodeLines(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的剧集ID")
		return
	}
	lines, err := s.store.ListEpisodeLines(id)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	if lines == nil {
		lines = []*storage.PlayLine{}
	}
	// 播放器线路面板要展示每个频道的可播放版本（时长/分辨率/大小），
	// 以及默认会播哪一条（active），不必让前端重复实现选源规则。
	type lineView struct {
		ChatID   int64  `json:"chat_id"`
		ChatName string `json:"chat_name"`
		// Segments 保留完整来源列表：经典界面仍在按线路/分段切换播放
		Segments     []storage.Source `json:"segments"`
		SegmentCount int              `json:"segment_count"`
		SourceID     int64            `json:"source_id"`
		Duration     float64          `json:"duration"`
		FileSize     int64            `json:"file_size"`
		Width        int              `json:"width"`
		Height       int              `json:"height"`
		Active       bool             `json:"active"`
	}
	var all []*storage.Source
	for _, line := range lines {
		for i := range line.Segments {
			all = append(all, &line.Segments[i])
		}
	}
	defaultSrc := pickFromSources(all)
	views := make([]lineView, 0, len(lines))
	for _, line := range lines {
		ptrs := make([]*storage.Source, 0, len(line.Segments))
		for i := range line.Segments {
			ptrs = append(ptrs, &line.Segments[i])
		}
		best := pickFromSources(ptrs)
		// 默认来源属于这条线路时，面板展示默认来源的信息（否则会显示同线路里
		// 那个更长的合集包时长，与默认实际播放的文件不符）。
		isDefault := false
		if defaultSrc != nil {
			for i := range line.Segments {
				if line.Segments[i].ID == defaultSrc.ID {
					best = &line.Segments[i]
					isDefault = true
					break
				}
			}
		}
		segs := line.Segments
		if segs == nil {
			segs = []storage.Source{}
		}
		v := lineView{
			ChatID: line.ChatID, ChatName: line.ChatName,
			Segments: segs, SegmentCount: len(segs),
		}
		if best != nil {
			v.SourceID = best.ID
			v.Duration = best.Duration
			v.FileSize = best.FileSize
			v.Width = best.Width
			v.Height = best.Height
		}
		// active 表示「默认会播这条线路」：以全局选出的默认来源所在线路为准。
		// 逐线路各挑各的会把只有合集包的线路也标成 active（默认却播别条），
		// 面板上就会出现两条「当前」。
		v.Active = isDefault
		views = append(views, v)
	}
	// 播放页需要剧集本身（集数）和所属短剧（标题、选集列表）
	episode, err := s.store.GetEpisode(id)
	if err != nil {
		writeError(w, http.StatusNotFound, "剧集不存在")
		return
	}
	progress, _ := s.store.GetEpisodeProgress(id)
	resp := map[string]any{
		"lines":    views,
		"episode":  episode,
		"progress": progress,
	}
	if show, err := s.store.GetShow(episode.ShowID); err == nil {
		resp["show"] = show
	}
	// 选集列表随 lines 一次返回，播放页不必再请求 /api/shows/{id}
	if eps, err := s.store.ListEpisodes(episode.ShowID); err == nil {
		if eps == nil {
			eps = []*storage.Episode{}
		}
		resp["episodes"] = eps
	}
	writeJSON(w, http.StatusOK, resp)
	// 播放页打开的同时把本集头两块预取进缓存：首帧请求到达时块 0/1
	// 大概率已经在了，起播少等一次 Telegram 往返。取流与播放共用
	// 同一路单一信号量（chunks.fetch 合并同块请求），不会重复拉同一块。
	go s.prefetchEpisode(context.Background(), episode)
}

// handleEpisodePlay 给宿主播放器用的稳定播放地址：自动选一路来源后直接输出视频流。
// 可选 ?chat=<频道ID> 指定线路，播放器切线路时用它固定到某个频道。
// 可选 ?vq=<变体ID> 指定清晰度（Telegram alt_documents），不传则用当前线路的默认版本。
// 不走 302：部分宿主播放器不跟随跳转、或跳转后丢掉 Range/请求头，直接出流更稳。
func (s *Server) handleEpisodePlay(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的剧集ID")
		return
	}
	if _, err := s.store.GetEpisode(id); err != nil {
		writeError(w, http.StatusNotFound, "剧集不存在")
		return
	}
	var chatID int64
	if v := strings.TrimSpace(r.URL.Query().Get("chat")); v != "" {
		chatID, err = strconv.ParseInt(v, 10, 64)
		if err != nil || chatID <= 0 {
			writeError(w, http.StatusBadRequest, "无效的线路")
			return
		}
	}
	var variantID int64
	if v := strings.TrimSpace(r.URL.Query().Get("vq")); v != "" {
		variantID, err = strconv.ParseInt(v, 10, 64)
		if err != nil || variantID <= 0 {
			writeError(w, http.StatusBadRequest, "无效的清晰度")
			return
		}
	}
	picked, err := s.pickEpisodeSource(id, chatID)
	if err != nil {
		writeError(w, http.StatusNotFound, "该线路暂无可播放的视频")
		return
	}
	if variantID > 0 {
		fixed, verr := s.sourceFromVariant(id, chatID, variantID)
		if verr != nil {
			writeError(w, http.StatusNotFound, verr.Error())
			return
		}
		picked = fixed
	}
	// 不在这里自动预取下一集：播放是流式长请求，播完才知道；若在
	// 播之前另起协程取下一集，会和当前播放抢同一全局信号量，还会
	// 污染变体（vq）选源的取流记录。预取由前端在 loadEpisode 时调
	// POST /api/episodes/{id}/prefetch-next 触发，播到 80% 再补一次。
	s.serveSource(w, r, picked)
}

// sourceFromVariant 把清晰度变体转成可流式播放的伪来源：
// 用变体自己的 doc_id/access_hash/file_reference/size，来源 ID 取负值以区分缓存与引用刷新。
func (s *Server) sourceFromVariant(episodeID, chatID, variantID int64) (*storage.Source, error) {
	v, err := s.store.GetSourceVariant(variantID)
	if err != nil {
		return nil, errors.New("该清晰度不存在")
	}
	src, err := s.store.GetSource(v.SourceID)
	if err != nil || src.EpisodeID != episodeID {
		return nil, errors.New("该清晰度不属于这一集")
	}
	if chatID > 0 && src.ChatID != chatID {
		return nil, errors.New("该清晰度不属于所选线路")
	}
	out := *src
	out.ID = -v.ID
	out.FileSize = v.FileSize
	out.Duration = v.Duration
	out.Width, out.Height = v.Width, v.Height
	out.Mime = v.Mime
	out.DocID, out.AccessHash, out.FileReference = v.DocID, v.AccessHash, v.FileReference
	return &out, nil
}

// qualityView 播放页清晰度菜单的一项。variant_id=0 表示主版本（Auto 的基准）。
type qualityView struct {
	VariantID int64  `json:"variant_id"`
	Height    int    `json:"height"`
	Width     int    `json:"width"`
	FileSize  int64  `json:"file_size"`
	Label     string `json:"label"`
	IsMain    bool   `json:"is_main"`
	// Codec 只用于同高度去重时的取舍，不下发前端
	Codec string `json:"-"`
}

// handleEpisodeQualities 返回这一集当前线路可选的清晰度。
// Telegram 的 alt_documents 是唯一来源：没有副版本时列表只有主版本，前端据此隐藏入口。
// 历史库入库时没存过副文档，这里按来源懒补一次（每来源只查一次，失败有冷却）。
func (s *Server) handleEpisodeQualities(w http.ResponseWriter, r *http.Request) {
	id, err := parsePathID(r, "id")
	if err != nil {
		writeError(w, http.StatusBadRequest, "无效的剧集ID")
		return
	}
	if _, err := s.store.GetEpisode(id); err != nil {
		writeError(w, http.StatusNotFound, "剧集不存在")
		return
	}
	var chatID int64
	if v := strings.TrimSpace(r.URL.Query().Get("chat")); v != "" {
		chatID, err = strconv.ParseInt(v, 10, 64)
		if err != nil || chatID <= 0 {
			writeError(w, http.StatusBadRequest, "无效的线路")
			return
		}
	}
	picked, err := s.pickEpisodeSource(id, chatID)
	if err != nil {
		writeError(w, http.StatusNotFound, "该线路暂无可播放的视频")
		return
	}
	if !picked.VariantsChecked && s.svc != nil && s.svc.IsAuthorized() && !tgclient.VariantsCoolingDown(picked.ID) {
		// 变体补查放到后台：接口立即返回当前已知档位，前端几秒后二次拉取。
		// 同步补查最长 8 秒会卡住整个清晰度接口——默认档位迟迟不生效，
		// 表现为「一直缓冲中，手动换清晰度才好」（2026-11-14 用户反馈）。
		if _, busy := s.refreshingVariants.LoadOrStore(picked.ID, true); !busy {
			go func() {
				defer s.refreshingVariants.Delete(picked.ID)
				bctx, bcancel := context.WithTimeout(context.Background(), 30*time.Second)
				defer bcancel()
				if _, verr := s.svc.RefreshSourceVariants(bctx, picked); verr != nil {
					log.Printf("清晰度补查失败 source=%d doc=%d: %v", picked.ID, picked.DocID, verr)
				}
			}()
		}
	}
	variants, err := s.store.ListSourceVariants(picked.ID)
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	list := make([]qualityView, 0, len(variants)+1)
	if picked.Height > 0 || picked.Width > 0 {
		list = append(list, qualityView{
			// 主版本用 -1：0 是「自动」的保留值，两者混用会让菜单同时标出两个「当前」。
			VariantID: -1, Height: picked.Height, Width: picked.Width,
			FileSize: picked.FileSize, Label: qualityLabel(picked.Width, picked.Height), IsMain: true,
		})
	}
	for _, v := range variants {
		list = append(list, qualityView{
			VariantID: v.ID, Height: v.Height, Width: v.Width,
			FileSize: v.FileSize, Label: qualityLabel(v.Width, v.Height), Codec: v.Codec,
		})
	}
	list = oneQualityPerHeight(list)
	writeJSON(w, http.StatusOK, map[string]any{
		"list":  list,
		"total": len(list),
	})
}

// oneQualityPerHeight 同一清晰度只保留一档，和 Telegram 的菜单一致：
// 同一条消息常同时带 H.264 与 HEVC 两个同分辨率版本。
// 取舍顺序：主版本（能正常播的原始文件）> H.264（浏览器兼容）> 体积更大的（画质更高）。
func oneQualityPerHeight(list []qualityView) []qualityView {
	best := map[int]qualityView{}
	order := make([]int, 0, len(list))
	for _, q := range list {
		h := shortSide(q.Width, q.Height)
		key := h
		if key == 0 {
			// 分辨率未知的各自独立，避免被合并掉
			key = -int(q.VariantID) - 1
		}
		cur, ok := best[key]
		if !ok {
			best[key] = q
			order = append(order, key)
			continue
		}
		if preferQuality(q, cur) {
			best[key] = q
		}
	}
	out := make([]qualityView, 0, len(order))
	for _, k := range order {
		out = append(out, best[k])
	}
	sort.SliceStable(out, func(i, j int) bool {
		hi, hj := shortSide(out[i].Width, out[i].Height), shortSide(out[j].Width, out[j].Height)
		if hi != hj {
			return hi > hj
		}
		return out[i].IsMain && !out[j].IsMain
	})
	return out
}

func preferQuality(a, b qualityView) bool {
	if a.IsMain != b.IsMain {
		return a.IsMain
	}
	pa, pb := playableCodec(a.Codec), playableCodec(b.Codec)
	if pa != pb {
		return pa
	}
	return a.FileSize > b.FileSize
}

// playableCodec 浏览器能直接解码的编码；空编码按可播处理（老数据/原始上传）。
func playableCodec(c string) bool {
	c = strings.ToLower(strings.TrimSpace(c))
	return c == "" || c == "h264" || c == "avc1"
}

// qualityLabel 按短边生成清晰度标签（竖屏 1080×1920 是 1080P），与播放器分辨率文案一致。
func qualityLabel(w, h int) string {
	s := shortSide(w, h)
	if s <= 0 {
		return ""
	}
	return strconv.Itoa(s) + "P"
}

func shortSide(w, h int) int {
	if w <= 0 || h <= 0 {
		return 0
	}
	if w < h {
		return w
	}
	return h
}

// pickFromSources 从一批来源里挑「正片」：
//   - 先排除标题声明了跨集范围的来源（`第1-2集` 这类多集合集文件）：
//     它包含的不是这一集的内容，只在没有单集来源时才作为兜底；
//   - 再取时长最长的那一组：频道常把预告片/试看和正片发成同一集，短片段不能当正片；
//   - 同长度时取体积最小的那个：码率越低网页拉流越快，卡顿越少；
//   - 时长相差 5 秒内视为同一长度：不同频道的压制/剪辑头尾差几秒是常事，
//     严格按秒比会选到那个只长 2 秒、却大几倍的高码率文件，播起来一直缓冲；
//   - 时长信息缺失（老数据没有 DocumentAttributeVideo）时视为同一组，同样取最小。
func pickFromSources(srcs []*storage.Source) *storage.Source {
	list := make([]*storage.Source, 0, len(srcs))
	for _, s := range srcs {
		if s != nil && s.FileSize > 0 {
			list = append(list, s)
		}
	}
	if len(list) == 0 {
		return nil
	}
	// 多集合集文件（标题写 `第1-2集`）单独放一边：默认线路必须是单集文件。
	if single := filterMultiEpisodeBundles(list); len(single) > 0 {
		list = single
	}
	maxDur := list[0].Duration
	for _, s := range list[1:] {
		if s.Duration > maxDur {
			maxDur = s.Duration
		}
	}
	// 同长度按 ±5 秒算：与最长时长相差 5 秒内的都视为同一组（同一内容的不同
	// 压制），组内取体积最小的，避免大文件取流卡顿。
	const sameDurationTolerance = 5.0
	cand := list[:0]
	for _, s := range list {
		if s.Duration >= maxDur-sameDurationTolerance {
			cand = append(cand, s)
		}
	}
	sort.SliceStable(cand, func(i, j int) bool {
		if cand[i].FileSize != cand[j].FileSize {
			return cand[i].FileSize < cand[j].FileSize
		}
		return cand[i].ID < cand[j].ID
	})
	return cand[0]
}

// reMultiEpisodeTitle 标题里声明了跨集范围：第1-2集 / 第一至二集 / 1-2合集。
// 这类文件是一个合集包，不属于任何单独一集。
var reMultiEpisodeTitle = regexp.MustCompile(`(?i)(?:第\s*(?:[0-9]{1,4}|[零一二三四五六七八九十百千两]{1,4})\s*[-~－～—–至到]\s*(?:[0-9]{1,4}|[零一二三四五六七八九十百千两]{1,4})\s*(?:[集话話回]|合集|合辑|合輯)|EP\s*-?\s*[0-9]{1,3}\s*[-~－～—–]\s*(?:EP\s*-?\s*)?[0-9]{1,3})`)

// sourceSpansMultipleEpisodes 该来源是否是多集合集文件。
// 只看标题（文件名或文案）：分集文件常见「剧名 第1集」「剧名1」，不含范围。
func sourceSpansMultipleEpisodes(s *storage.Source) bool {
	if s == nil {
		return false
	}
	return reMultiEpisodeTitle.MatchString(s.FileName) || reMultiEpisodeTitle.MatchString(s.Caption)
}

// filterMultiEpisodeBundles 去掉「多集合集包」来源；没有可替代的单集来源时返回空，
// 由调用方回退到原列表。
//
// 只有「标题声明跨集范围」还不够：同一相册的每条视频常共享
// 「第1-3集 连载中 全系列完整版」这种整剧文案，文件本身仍是一集。
// 因此再加时长判据——合集包必须明显更长（≥1.5 倍）于同集其他来源，
// 例如真实库合并进来的 720s「第1-2集」对比三条 360s 单集。
func filterMultiEpisodeBundles(list []*storage.Source) []*storage.Source {
	if len(list) < 2 {
		return nil
	}
	// 同集的「单集典型时长」：用未声明跨集范围的来源，没有则用全部来源的中位数。
	var normal []float64
	for _, s := range list {
		if !sourceSpansMultipleEpisodes(s) && s.Duration > 0 {
			normal = append(normal, s.Duration)
		}
	}
	base := medianDuration(list)
	if len(normal) > 0 {
		base = medianOf(normal)
	}
	if base <= 0 {
		return nil
	}
	out := make([]*storage.Source, 0, len(list))
	for _, s := range list {
		if sourceSpansMultipleEpisodes(s) && s.Duration >= 1.5*base {
			continue
		}
		out = append(out, s)
	}
	if len(out) == 0 {
		return nil
	}
	return out
}

func medianDuration(list []*storage.Source) float64 {
	ds := make([]float64, 0, len(list))
	for _, s := range list {
		if s.Duration > 0 {
			ds = append(ds, s.Duration)
		}
	}
	return medianOf(ds)
}

func medianOf(ds []float64) float64 {
	if len(ds) == 0 {
		return 0
	}
	sort.Float64s(ds)
	// 取偏小的一侧：偶数个来源时偏低值，避免一条超长合集把基准抬高、
	// 反而让合集自己通过判据。
	return ds[(len(ds)-1)/2]
}

// pickEpisodeSource 挑一个可播放来源：同一集可能有多段 / 多频道。
// 指定 chatID 时只在该频道的来源里挑（播放器切线路）。返回的指针来自 lines 切片副本，
// 调用方只读使用。
func (s *Server) pickEpisodeSource(episodeID, chatID int64) (*storage.Source, error) {
	lines, err := s.store.ListEpisodeLines(episodeID)
	if err != nil {
		return nil, err
	}
	var all []*storage.Source
	for _, line := range lines {
		if chatID > 0 && line.ChatID != chatID {
			continue
		}
		for i := range line.Segments {
			all = append(all, &line.Segments[i])
		}
	}
	picked := pickFromSources(all)
	if picked == nil {
		return nil, errors.New("该集暂无可播放的视频")
	}
	return picked, nil
}
