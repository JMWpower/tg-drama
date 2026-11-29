// Package parser 补充：剧名可信度评分。
package parser

import (
	"strings"
	"unicode"
)

// LowConfidenceThreshold 低于该分视为「无法判定是正确剧名」，
// 走榜单匹配，匹配不上的进设置页手动匹配队列并从列表隐藏（搜索仍可见）。
const LowConfidenceThreshold = 60

// NameConfidence 剧名可信度 0–100：名字形态 + 来源证据。
//
// hasTitle：来源文案里有《》/容器或 #标签 与剧名一致——发布者明确
// 给出的剧名，是最强证据（单条来源 + 容器就能把一个 4 字名推到 70 分以上）。
// sources/chats/episodes：来源数 / 频道数 / 集数——多方印证：
// 同一个名字被多个频道、多个来源用过，基本不可能是文件名残片或口语。
//
// 评分基准 50 分：
// - 垃圾名/分类词：0 分（IsJunkShowName/IsGenreWord 一票否决）。
// - 容器/标签证据：+35。
// - 名字长度：1 字 -30；2 字 -15；3–15 字 +5；21–30 字 -15；>30 字 -25。
// - 无汉字：单个词（无空格，多半是文件名/哈希残片）-20；带空格的英文名 -5。
// - 来源数：1 条 -10；5–19 条 +10；≥20 条 +15。
// - 频道数：2 个 +10；≥3 个 +15。
// - 集数：1 集 -5；3–9 集 +5；≥10 集 +10。
func NameConfidence(name string, hasTitle bool, sources, chats, episodes int) int {
	norm := Normalize(name)
	if norm == "" || IsJunkShowName(name) || IsGenreWord(norm) {
		return 0
	}
	score := 50
	if hasTitle {
		score += 35
	}
	runes := []rune(norm)
	switch {
	case len(runes) == 1:
		score -= 30
	case len(runes) == 2:
		score -= 15
	case len(runes) <= 15:
		score += 5
	case len(runes) > 30:
		score -= 25
	case len(runes) > 20:
		score -= 15
	}
	if !hasHan(norm) {
		// 空格按原名判断：归一化会去掉空格，"Squid Game" 的原名带空格，
		// 说明它是词组不是单个代码/哈希残片。
		if strings.Contains(name, " ") {
			score -= 5
		} else {
			score -= 20
		}
	}
	switch {
	case sources <= 1:
		score -= 10
	case sources >= 20:
		score += 15
	case sources >= 5:
		score += 10
	}
	switch {
	case chats >= 3:
		score += 15
	case chats >= 2:
		score += 10
	}
	switch {
	case episodes <= 1:
		score -= 5
	case episodes >= 10:
		score += 10
	case episodes >= 3:
		score += 5
	}
	if score < 0 {
		return 0
	}
	if score > 100 {
		return 100
	}
	return score
}

func hasHan(s string) bool {
	for _, r := range s {
		if unicode.Is(unicode.Han, r) {
			return true
		}
	}
	return false
}
