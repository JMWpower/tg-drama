package web

import (
	"context"
	"log"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tgdrama/internal/storage"
)

// ---- 管理 ----

// handleChats 频道管理面板的数据：频道列表 + 每个频道的消息/来源数量 + 是否正在同步
func (s *Server) handleChats(w http.ResponseWriter, r *http.Request) {
	s.writeChats(w, false, "")
}

// handleChatsRefresh 打开频道管理时先向 Telegram 拉一次对话列表再返回：
// 新加入的频道、改过名的频道立刻出现在面板里，省得用户以为「只有这些」。
// 没登录或拉取失败时退回本地列表，面板照常可用。
func (s *Server) handleChatsRefresh(w http.ResponseWriter, r *http.Request) {
	refreshed := false
	var refreshErr string
	if s.svc != nil && s.svc.IsAuthorized() {
		ctx, cancel := context.WithTimeout(r.Context(), 12*time.Second)
		if err := s.svc.RefreshChats(ctx); err == nil {
			refreshed = true
		} else {
			// 失败也把原因带回去：前端要能区分「更新成功」和「显示的是本地旧列表」，
			// 否则用户会以为频道真的只有这些。
			refreshErr = err.Error()
		}
		cancel()
	}
	s.writeChats(w, refreshed, refreshErr)
}

// writeChats 输出频道面板数据；refreshed 表示刚刚成功向 Telegram 拉过对话列表，
// refreshErr 非空时表示这次刷新失败、返回的是本地列表。
func (s *Server) writeChats(w http.ResponseWriter, refreshed bool, refreshErr string) {
	list, err := s.store.ListChatStats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	enabled, syncing := 0, 0
	for i := range list {
		if list[i].Enabled {
			enabled++
		}
		if s.svc != nil && s.svc.ChatSyncing(list[i].TgChatID) {
			syncing++
			list[i].Syncing = true
		}
	}
	if list == nil {
		list = []storage.ChatStat{}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"list": list, "total": len(list), "enabled": enabled, "syncing": syncing, "refreshed": refreshed,
		"refresh_error": refreshErr,
	})
}

// ChatRecommend 推荐面板里的一条频道：带可加入的 Telegram 链接
type ChatRecommend struct {
	Name     string `json:"name"`
	Username string `json:"username"`
	TgChatID int64  `json:"tg_chat_id"`
	URL      string `json:"url"`
	// Joined 当前账号是否还在这个频道里：已加入的行前端显示「已加入」且不可点，
	// 避免重复点开 Telegram 加入。
	Joined bool `json:"joined"`
}

// defaultRecommendChannels 推荐面板的兜底清单：库里没有任何已启用频道时用。
// 库里有频道时优先用库里的（那是当前/之前账号实际加入的短剧频道，
// 新账号登录时照单全加入才不会没数据）；兜底这 3 个只在库是空时出现。
// 没有公开用户名的私有频道拿不到对外链接，别人点了也加不进去，不列入推荐。
var defaultRecommendChannels = []ChatRecommend{
	{Name: "小黄鸭AI短剧｜成人短剧｜黄果短剧｜免费短剧｜黄豆短剧", Username: "aiduanju_huang_666_888", TgChatID: 4425471457},
	{Name: "AI成人短剧 免费看 【黄果短剧】", Username: "ASC2256", TgChatID: 3894893955},
	{Name: "Ai成人短剧 免费看", Username: "Air1855555", TgChatID: 4341680939},
}

// recommendChannels 推荐频道清单：库里已启用的频道（带公开用户名）在前，
// 兜底清单里库里没有的补在后面，按 TgChatID 去重。
// 新账号登录时照这份清单一键加入，就能拿到之前账号的全部短剧频道，
// 而不是只有兜底的 3 个。
func (s *Server) recommendChannels() []ChatRecommend {
	seen := make(map[int64]bool)
	out := make([]ChatRecommend, 0, len(defaultRecommendChannels)+8)
	if enabled, err := s.store.ListEnabledChats(); err == nil {
		for _, c := range enabled {
			u := strings.TrimSpace(strings.TrimPrefix(c.Username, "@"))
			if u == "" || c.TgChatID == 0 || seen[c.TgChatID] {
				continue
			}
			seen[c.TgChatID] = true
			out = append(out, ChatRecommend{Name: c.Name, Username: u, TgChatID: c.TgChatID})
		}
	}
	for _, d := range defaultRecommendChannels {
		if seen[d.TgChatID] {
			continue
		}
		seen[d.TgChatID] = true
		out = append(out, d)
	}
	return out
}

// joinPromptAccountKey 上次提示过加入频道的账号（Telegram user ID，KV 存）。
const joinPromptAccountKey = "join_prompt_account_id"

// handleChatRecommend 返回推荐频道：动态清单全量展示，与当前账号是否已加入无关。
// 「已加入」只是角标：本地有这个频道时再问一次 Telegram 拿实时状态，
// 拿不到状态就按已加入显示（能采集说明在对话列表里）。
func (s *Server) handleChatRecommend(w http.ResponseWriter, r *http.Request) {
	recs := s.recommendChannels()
	local, err := s.store.ListChats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	byID := make(map[int64]*storage.Chat, len(local))
	for _, c := range local {
		byID[c.TgChatID] = c
	}
	match := make([]*storage.Chat, 0, len(recs))
	for _, d := range recs {
		if c := byID[d.TgChatID]; c != nil {
			match = append(match, c)
		}
	}
	var joined map[int64]bool
	if s.svc != nil && len(match) > 0 {
		joined = s.svc.JoinedChannels(r.Context(), match)
	}
	list := make([]ChatRecommend, 0, len(recs))
	for _, d := range recs {
		u := strings.TrimSpace(strings.TrimPrefix(d.Username, "@"))
		in, known := joined[d.TgChatID]
		d.Username = u
		if u != "" {
			d.URL = "https://t.me/" + u
		}
		d.Joined = known && in
		if !known && byID[d.TgChatID] != nil {
			d.Joined = true
		}
		list = append(list, d)
	}
	writeJSON(w, http.StatusOK, map[string]any{"list": list, "total": len(list)})
}

// handleJoinPrompt 新账号首次使用时，是否要弹出「加入这些短剧频道」提醒。
// 弹出的条件（缺一不可）：
//  1. 已登录；
//  2. 推荐清单里有当前账号还没加入的频道（问一次 Telegram 拿实时状态）；
//  3. 是新账号（当前 user ID 与 KV 里上次提示过的账号不同），
//     或者库里没有任何剧（没内容）。
//
// 满足条件时把当前账号记进 KV：下次启动就不再算「新账号」，
// 只有「没内容」时才会再次提醒——取消不加入的用户不会被反复打扰，
// 但一直没内容的新账号每次启动都会再看到提醒。
// reason: "new_account"（新账号）或 "no_content"（没内容）。
func (s *Server) handleJoinPrompt(w http.ResponseWriter, r *http.Request) {
	empty := map[string]any{"show": false, "channels": []ChatRecommend{}, "total": 0, "reason": ""}
	if s.svc == nil || !s.svc.IsAuthorized() {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	recs := s.recommendChannels()
	if len(recs) == 0 {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	// 新账号？当前 user ID 与 KV 里上次提示过的账号不同即为新账号。
	// 拿不到账号 ID 时按「不是新账号」处理，只靠「没内容」触发。
	selfID, _ := s.svc.SelfID(r.Context())
	isNewAccount := false
	if selfID != 0 {
		last, _, _ := s.store.GetKV(joinPromptAccountKey)
		isNewAccount = last != strconv.FormatInt(selfID, 10)
	}
	local, err := s.store.ListChats()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	byID := make(map[int64]*storage.Chat, len(local))
	for _, c := range local {
		byID[c.TgChatID] = c
	}
	match := make([]*storage.Chat, 0, len(recs))
	for _, d := range recs {
		if c := byID[d.TgChatID]; c != nil {
			match = append(match, c)
		}
	}
	// 实时加入状态：API 成功时以它为准（不在返回里的频道就是没加入）；
	// API 失败（joined==nil）时才回退到本地记录——但新账号不能回退，
	// 因为库里的频道是旧账号加入的，新账号还没加入。
	var joined map[int64]bool
	if len(match) > 0 {
		joined = s.svc.JoinedChannels(r.Context(), match)
	}
	var todo []ChatRecommend
	for _, d := range recs {
		u := strings.TrimSpace(strings.TrimPrefix(d.Username, "@"))
		if u == "" {
			continue
		}
		d.Username = u
		d.URL = "https://t.me/" + u
		if joined != nil {
			if in, known := joined[d.TgChatID]; known && in {
				d.Joined = true
				continue
			}
		} else if !isNewAccount && byID[d.TgChatID] != nil {
			// 拿不到状态、且不是新账号：本地有这个频道，算已加入
			d.Joined = true
			continue
		}
		d.Joined = false
		todo = append(todo, d)
	}
	if len(todo) == 0 {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	// 新账号提醒的前提：实时加入状态查到了（joined != nil），或者库里没内容。
	// 查状态失败时（joined == nil）不能把「查不到」当成「没加入」——启动负载大
	// 时这次查询可能超时，老账号会被误判成新账号，对着已经加入的频道弹加入提醒；
	// 库里有内容时这次先不弹，下次启动再查就是了。
	n, countErr := s.store.CountShows()
	noContent := countErr == nil && n == 0
	reason := ""
	if isNewAccount && (joined != nil || noContent) {
		reason = "new_account"
	} else if noContent {
		reason = "no_content"
	}
	if reason == "" {
		writeJSON(w, http.StatusOK, empty)
		return
	}
	// 记下这个账号已被提示过：下次启动不再算「新账号」，
	// 只有一直没内容时才会再次提醒。
	if selfID != 0 {
		_ = s.store.SetKV(joinPromptAccountKey, strconv.FormatInt(selfID, 10))
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"show": true, "channels": todo, "total": len(todo), "reason": reason,
	})
}

// handleChatsJoinRecommend 一键加入全部推荐频道：
// 已是成员的跳过，加入成功/已存在的频道入库并强制启用，随后立刻回填历史。
// 加入完成后把这些频道整理进 Telegram 的「短剧」分组（不在主聊天列表里
// 出现），不影响账号正常使用。首次使用引导调用；失败逐个返回，不互相影响。
func (s *Server) handleChatsJoinRecommend(w http.ResponseWriter, r *http.Request) {
	if s.svc == nil || !s.svc.IsAuthorized() {
		writeError(w, http.StatusServiceUnavailable, "未登录 Telegram，无法加入频道")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 120*time.Second)
	defer cancel()
	recs := s.recommendChannels()
	usernames := make([]string, 0, len(recs))
	for _, c := range recs {
		usernames = append(usernames, c.Username)
	}
	res := s.svc.JoinChannels(ctx, usernames)
	// 加入后整理分组：只整理本次加入/已在的推荐频道（库里已启用）。
	organize := s.organizeEnabledDramaChannels(ctx)
	writeJSON(w, http.StatusOK, map[string]any{"join": res, "organize": organize})
}

// organizeEnabledDramaChannels 把库里已启用的短剧频道整理进「短剧」分组。
// 整理失败不影响加入本身的结果，调用方把结果一并返回给前端展示。
func (s *Server) organizeEnabledDramaChannels(ctx context.Context) any {
	enabled, err := s.store.ListEnabledChats()
	if err != nil || len(enabled) == 0 {
		return map[string]any{"error": "没有可整理的频道"}
	}
	res, err := s.svc.OrganizeDramaChannels(ctx, enabled)
	if err != nil {
		return map[string]any{"error": err.Error()}
	}
	return res
}

// handleChatsOrganize 手动把已启用的短剧频道整理进「短剧」分组
// （已加入的老账号用；新账号走一键加入，加入后自动整理）。
func (s *Server) handleChatsOrganize(w http.ResponseWriter, r *http.Request) {
	if s.svc == nil || !s.svc.IsAuthorized() {
		writeError(w, http.StatusServiceUnavailable, "未登录 Telegram，无法整理分组")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 60*time.Second)
	defer cancel()
	writeJSON(w, http.StatusOK, s.organizeEnabledDramaChannels(ctx))
}

// handleToggleChat 启用/停用频道；启用后立刻在后台补拉该频道的消息
func (s *Server) handleToggleChat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TgChatID int64 `json:"tg_chat_id"`
		Enabled  bool  `json:"enabled"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.store.SetChatEnabled(body.TgChatID, body.Enabled); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	started := false
	if body.Enabled && s.svc != nil {
		// 人工重新启用：清掉守卫状态（无标签计数归零，消息数检查免检），
		// 免得守卫按旧证据立刻再关一次
		s.svc.ResetGuard(body.TgChatID)
		started = s.svc.KickChatSync(body.TgChatID)
	}
	// 停用频道时把已入库的数据一并删掉：停用的频道不再采集，留着只会占空间
	// （用户明确要求「关闭频道时同步删除数据库数据」）。频道行保留，方便重新启用。
	var purged *storage.PurgeStats
	if !body.Enabled {
		st, err := s.store.PurgeChatData(body.TgChatID)
		if err != nil {
			log.Printf("停用频道后清理数据失败: %v", err)
		} else {
			purged = &st
			s.store.Vacuum()
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{"ok": true, "syncing": started, "enabled": body.Enabled, "purged": purged})
}

// handleChatSync 手动让某个频道立即在后台同步（不改变启用状态）
func (s *Server) handleChatSync(w http.ResponseWriter, r *http.Request) {
	var body struct {
		TgChatID int64 `json:"tg_chat_id"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil || body.TgChatID == 0 {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if s.svc == nil || !s.svc.IsAuthorized() {
		writeError(w, http.StatusServiceUnavailable, "未登录 Telegram，无法同步")
		return
	}
	if !s.svc.KickChatSync(body.TgChatID) {
		writeJSON(w, http.StatusOK, map[string]any{"started": false, "message": "该频道正在同步中"})
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"started": true})
}
