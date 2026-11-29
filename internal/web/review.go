// Package web 补充：剧名可信度评估与榜单/站点自动匹配（手动匹配已移除）。
package web

import (
	"context"
	"log"
	"strings"
	"time"

	"tgdrama/internal/parser"
	"tgdrama/internal/rankings"
	"tgdrama/internal/storage"
)

// boardAutoRenameScore 榜单自动改名的相似度门槛：0.85 以上才认为
// 榜单标题就是这部剧的正确名（Dice 二元组相似度，与排行榜模糊匹配同口径）。
const boardAutoRenameScore = 0.85

// boardSuggestScore 站点搜索建议的记录门槛：0.6 以上才把建议写进库里
// （手动匹配已移除，建议目前只留库里、不在任何界面展示）。
const boardSuggestScore = 0.6

// ReevaluateShowNames 剧名可信度评估：
//
//  1. 按名字形态 + 来源证据给每部剧打分；
//  2. 边界分数（容器/标签证据能救回来）的剧查一次文案证据再打分；
//  3. 仍低于阈值的去榜单标题里找正确名，够像就自动改名；
//  4. 榜单也匹配不上的记为待定（review_state='pending'），
//     除搜索外其余地方暂时不显示（手动匹配已移除，不再有人工定名入口）；
//  5. 以前待定、现在证据够了的放回列表。
//
// 用户已确认/已忽略的剧（'confirmed'/'dismissed'）不动。
// 榜单服务未启用时跳过第 3 步，只做评分与入队。
// 返回（自动改名数，待定总数）。
func (s *Server) ReevaluateShowNames() (matched, queued int, err error) {
	stats, err := s.store.ListShowNameStats()
	if err != nil {
		return 0, 0, err
	}
	scores := make(map[int64]int, len(stats))
	needEvidence := make([]int64, 0, len(stats))
	for _, st := range stats {
		scores[st.ShowID] = parser.NameConfidence(st.Name, false, st.Sources, st.Chats, st.Episodes)
		if scores[st.ShowID] < parser.LowConfidenceThreshold &&
			scores[st.ShowID] >= parser.LowConfidenceThreshold-35 {
			needEvidence = append(needEvidence, st.ShowID)
		}
	}
	if len(needEvidence) > 0 {
		titled, err := s.store.TitleEvidence(needEvidence)
		if err != nil {
			return 0, 0, err
		}
		for _, st := range stats {
			if !titled[st.ShowID] {
				continue
			}
			scores[st.ShowID] = parser.NameConfidence(st.Name, true, st.Sources, st.Chats, st.Episodes)
		}
	}
	byID := make(map[int64]storage.ShowNameStats, len(stats))
	for _, st := range stats {
		byID[st.ShowID] = st
	}
	for _, st := range stats {
		score := scores[st.ShowID]
		if score >= parser.LowConfidenceThreshold {
			// 可信：放回列表（以前在队列里的也放回），只刷新分数。
			if score != st.Confidence || st.ReviewState != "" {
				if err := s.store.SetShowConfidence(st.ShowID, score, ""); err != nil {
					return 0, 0, err
				}
			}
			continue
		}
		// 低可信度：先去榜单找正确名。
		if s.rank != nil {
			if title, bs := s.rank.MatchBoardTitle(st.Name); bs >= boardAutoRenameScore {
				renamed, err := s.store.RenameShow(st.ShowID, title)
				if err != nil {
					return 0, 0, err
				}
				if renamed {
					matched++
					continue
				}
				// 新名已是另一部剧：不自动改名，留给用户在网页上合并。
				log.Printf("[review] 榜单标题 %q 已是另一部剧，%q 留待手动处理", title, st.Name)
			}
		}
		if score != st.Confidence || st.ReviewState != storage.ReviewStatePending {
			if err := s.store.SetShowConfidence(st.ShowID, score, storage.ReviewStatePending); err != nil {
				return 0, 0, err
			}
		}
	}
	queued, err = s.store.CountReviewQueue()
	if err != nil {
		return 0, 0, err
	}
	return matched, queued, nil
}

// searchMatchDelay 站点搜索匹配时，队列里两部剧之间停顿多久：
// 别把站点打烦，也给取消留机会。
const searchMatchDelay = 300 * time.Millisecond

// StartSearchMatchQueue 在后台启动一次站点搜索匹配（队列里的待匹配剧
// 逐部去站点搜索找正确名）。已在跑时直接返回，不重复启动。
func (s *Server) StartSearchMatchQueue() bool {
	s.searchMu.Lock()
	if s.searchRunning {
		s.searchMu.Unlock()
		return false
	}
	s.searchRunning = true
	s.searchMu.Unlock()
	go func() {
		defer func() {
			s.searchMu.Lock()
			s.searchRunning = false
			s.searchMu.Unlock()
		}()
		renamed, suggested := s.SearchMatchQueue(context.Background())
		log.Printf("[review] 站点搜索匹配完成：自动改名 %d 部，新建议 %d 条", renamed, suggested)
	}()
	return true
}

// ReevaluateAndSearch 可信度评估（榜单匹配 + 入队）后，再在后台启动一次
// 站点搜索匹配。启动、榜单刷新、手动重新评估都走这里。
func (s *Server) ReevaluateAndSearch() (matched, queued int, err error) {
	matched, queued, err = s.ReevaluateShowNames()
	if err != nil {
		return 0, 0, err
	}
	s.StartSearchMatchQueue()
	return matched, queued, nil
}

// SearchMatchQueue 站点搜索匹配（同步，跑在后台协程里）：
// 对队列里的每一部待匹配剧，用疑似词搜五个站点，拿候选剧名做相似度验证。
// 够像（≥0.85）就自动改名；只是可能（≥0.6）就把建议存进库里，设置页展示。
// 榜单服务未启用时直接返回。逐部处理、部与部之间停顿，单个站点失败
// 不影响其他站；ctx 取消时停下。
func (s *Server) SearchMatchQueue(ctx context.Context) (renamed, suggested int) {
	if s.rank == nil {
		return 0, 0
	}
	entries, err := s.store.ListReviewQueue()
	if err != nil {
		log.Printf("[review] 站点搜索匹配读队列失败: %v", err)
		return 0, 0
	}
	for _, e := range entries {
		select {
		case <-ctx.Done():
			return renamed, suggested
		default:
		}
		// 用户可能在任务跑着的时候手动处理了这部剧：改名前再确认一次
		// 它还在队列里，别覆盖用户的决定。
		cur, err := s.store.GetShow(e.Show.ID)
		if err != nil || cur.ReviewState != storage.ReviewStatePending {
			continue
		}
		query := rankings.SearchQuery(cur.Name)
		if query == "" {
			continue
		}
		cands := s.rank.SearchTitles(ctx, query)
		if len(cands) == 0 {
			continue
		}
		title, score, sites := rankings.MatchSearchCandidates(cur.Name, cands)
		if title == "" || score <= 0 {
			continue
		}
		if score >= boardAutoRenameScore {
			ok, err := s.store.RenameShow(cur.ID, title)
			if err != nil {
				log.Printf("[review] 站点搜索自动改名 %q → %q 失败: %v", cur.Name, title, err)
			} else if ok {
				renamed++
				log.Printf("[review] 站点搜索自动改名：%q → %q（%.2f，%s）", cur.Name, title, score, strings.Join(sites, "/"))
			} else {
				log.Printf("[review] 站点搜索找到 %q（%.2f），但已是另一部剧，留待手动处理", title, score)
			}
		} else if score >= boardSuggestScore {
			if err := s.store.SetShowSuggestion(cur.ID, title, score); err != nil {
				log.Printf("[review] 保存搜索建议失败（%q）: %v", cur.Name, err)
			} else {
				suggested++
			}
		} else {
			// 上次搜到的建议这次没了（站点下架等）：清掉，避免给用户看过期建议。
			_ = s.store.SetShowSuggestion(cur.ID, "", 0)
		}
		// 每部之间都停顿（含改名那部）：别把站点打烦。
		select {
		case <-ctx.Done():
			return renamed, suggested
		case <-time.After(searchMatchDelay):
		}
	}
	return renamed, suggested
}
