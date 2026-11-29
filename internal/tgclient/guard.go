package tgclient

import (
	"fmt"
	"log"
	"strconv"

	"tgdrama/internal/parser"
	"tgdrama/internal/storage"
)

// 入库守卫：频道内容落盘数据库时做两项检测，命中任一即关闭频道（停止采集，
// 已入库数据保留，频道管理页重新启用可恢复）。
//
//  1. 成人门：只查每个频道最开始的 20 条视频内容，分两轮各 10 条——
//     频道名带成人标记（29 词表 + 黄果/黄豆）时直接通过（名字是频道自己的宣言）；
//     否则第一轮 10 条里有一条带成人标签即通过，之后永不再查；
//     第一轮 10 条全无标签时先不关，再查第二轮 10 条确认（早期帖子标签
//     不全的成人频道常在这里——实测某成人频道前 10 条 0 标签、后 10 条 3 标签）；
//     两轮 20 条全无标签才关闭频道、不落盘。这个短剧库只显示成人短剧，
//     非成人频道（动漫短剧等）会被这道门拦下。
//     新频道首次同步时 20 条都在前两页内判定，不通过则整页不存；已同步频道
//     按新到的内容顺序查，关掉后已入库数据不再显示（列表只查启用频道）。
//  2. 消息数量：频道消息总数比已启用频道均值多出 1000 条以上，视为异常
//     频道（错加的大频道/灌水频道），关闭，不读不存。均值每次现算：
//     当前已启用频道（不含本频道）的平均入库条数，频道多了自动跟着变，
//     不会因后期加频道而失效；没有可比基线时跳过。
//
// 误关可恢复：人工在频道管理页重新启用或重新加入时，守卫按旧证据不再
// 立刻关一次（成人门已判定的不再重查，消息数检查免检）；之后新内容
// 若重新攒满两轮无标签，仍会再次触发关闭。
const (
	// guardGateItems 成人门每轮查这么多条视频。
	guardGateItems = 10
	// guardGateWindows 成人门最多查这么多轮（两轮 20 条全无标签才关闭）。
	guardGateWindows = 2
	// guardCountRatio 频道入库来源数超过已启用频道均值这么多倍，视为异常大频道，
	// 关闭频道。必须是倍数而不是固定条数：实测 12 个正常频道里最大的 5166 条，
	// 均值才 3389 条，+1000 的绝对门槛会把自家最大的几个频道全误关；
	// 而错加的大频道通常是均值的 5~10 倍，3 倍既关得住异常、又误伤不了正常频道。
	guardCountRatio = 3
)

// guardGateCheckedKey 成人门已查条数（kv 持久化，进程重启后接着查）。
func guardGateCheckedKey(tgID int64) string { return fmt.Sprintf("guard_gate_checked_%d", tgID) }

// guardGateLabeledKey 成人门已查内容里是否出现过带标签的（kv 持久化）。
func guardGateLabeledKey(tgID int64) string { return fmt.Sprintf("guard_gate_labeled_%d", tgID) }

// guardExemptKey 人工重开后的消息数检查免检标记（kv 持久化）。
func guardExemptKey(tgID int64) string { return fmt.Sprintf("guard_count_exempt_%d", tgID) }

// guardGateChecked 成人门已查条数（调用方须持有 guardMu；首次读 kv）。
func (s *Service) guardGateChecked(tgID int64) int {
	if n, ok := s.guardGateCheckedN[tgID]; ok {
		return n
	}
	n := 0
	if v, ok, err := s.db.GetKV(guardGateCheckedKey(tgID)); err == nil && ok {
		n, _ = strconv.Atoi(v)
	}
	s.guardGateCheckedN[tgID] = n
	return n
}

// guardGateLabeled 成人门已查内容里是否出现过带标签的（调用方须持有 guardMu；首次读 kv）。
func (s *Service) guardGateLabeled(tgID int64) bool {
	if b, ok := s.guardGateLabeledB[tgID]; ok {
		return b
	}
	b := false
	if v, ok, err := s.db.GetKV(guardGateLabeledKey(tgID)); err == nil && ok {
		b = v == "1"
	}
	s.guardGateLabeledB[tgID] = b
	return b
}

func (s *Service) setGuardGateChecked(tgID int64, n int) {
	s.guardGateCheckedN[tgID] = n
	if err := s.db.SetKV(guardGateCheckedKey(tgID), strconv.Itoa(n)); err != nil {
		log.Printf("保存频道 %d 成人门已查条数失败: %v", tgID, err)
	}
}

func (s *Service) setGuardGateLabeled(tgID int64, b bool) {
	s.guardGateLabeledB[tgID] = b
	v := "0"
	if b {
		v = "1"
	}
	if err := s.db.SetKV(guardGateLabeledKey(tgID), v); err != nil {
		log.Printf("保存频道 %d 成人门标签标记失败: %v", tgID, err)
	}
}

// guardGateCheck 入库守卫·成人门：只查每个频道最开始的 20 条视频，分两轮各 10 条。
// 频道名带成人标记时直接通过；任一轮里出现带标签的即通过，之后永不再查；
// 两轮 20 条全无标签才关闭频道，返回 true（调用方应立即停止本页及后续入库）。
// 已判定的频道直接返回 false。
func (s *Service) guardGateCheck(c *storage.Chat, text string) bool {
	s.guardMu.Lock()
	checked := s.guardGateChecked(c.TgChatID)
	if checked >= guardGateItems*guardGateWindows {
		s.guardMu.Unlock()
		return false
	}
	// 频道名本身就是成人宣言：直接通过，不再查内容
	if checked == 0 && parser.IsAdultChannelName(c.Name) {
		s.setGuardGateChecked(c.TgChatID, guardGateItems*guardGateWindows)
		s.guardMu.Unlock()
		log.Printf("守卫成人门：频道 %s 名字带成人标记，直接通过", c.Name)
		return false
	}
	labeled := s.guardGateLabeled(c.TgChatID)
	if parser.HasAdultMarker(text) {
		labeled = true
		s.setGuardGateLabeled(c.TgChatID, true)
	}
	checked++
	s.setGuardGateChecked(c.TgChatID, checked)
	if labeled {
		// 任一轮里出现带标签的即通过，之后永不再查
		s.setGuardGateChecked(c.TgChatID, guardGateItems*guardGateWindows)
		s.guardMu.Unlock()
		return false
	}
	if checked == guardGateItems {
		// 第一轮 10 条全无标签：先不关，再查 10 条确认——
		// 早期帖子标签不全的成人频道常在这里被误关
		log.Printf("守卫成人门：频道 %s 最开始 10 条都没有成人标签，再查 10 条确认", c.Name)
		s.guardMu.Unlock()
		return false
	}
	if checked < guardGateItems*guardGateWindows {
		s.guardMu.Unlock()
		return false
	}
	s.guardMu.Unlock()
	s.guardDisableChat(c, fmt.Sprintf("最开始 %d 条短剧内容（分两轮各 %d 条）都没有成人内容标签", guardGateItems*guardGateWindows, guardGateItems))
	return true
}

// guardDisableChat 守卫关闭频道：停用采集（不删已入库数据，
// 与频道管理页人工停用时删数据的行为不同），并把内存里的启用标记一并翻掉，
// 让同一轮同步里后续的 ingestPage 立刻停下来。
func (s *Service) guardDisableChat(c *storage.Chat, reason string) {
	if err := s.db.SetChatEnabled(c.TgChatID, false); err != nil {
		log.Printf("守卫关闭频道 %s 失败: %v", c.Name, err)
		return
	}
	c.Enabled = false
	log.Printf("守卫已关闭频道 %s：%s，停止采集（已入库数据保留，频道管理页重新启用可恢复）", c.Name, reason)
}

// guardCountExempt 该频道是否免检消息数（人工重开后置 1）。
func (s *Service) guardCountExempt(tgID int64) bool {
	v, ok, err := s.db.GetKV(guardExemptKey(tgID))
	return err == nil && ok && v == "1"
}

// ResetGuard 人工重新启用频道时清掉守卫状态：消息数检查免检——
// 人已经看过这个频道了，不应按旧证据立刻再关一次。成人门不碰：
// 已判定的（通过或关闭）不再重查；还没查满 10 条的，继续接着查。
// 注意：新加入的频道不要调这个（没有旧证据要清，成人门和消息数检查都应正常跑）。
func (s *Service) ResetGuard(tgID int64) {
	_ = s.db.SetKV(guardExemptKey(tgID), "1")
}
