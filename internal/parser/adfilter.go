// 广告/菠菜关键词过滤（借鉴 Python 版 tgdrama_all 的 AD_KEYWORDS）。
//
// 频道里的投注/赌博/推广帖会混进剧库：标题带「百家乐」「开云」「注册送」
// 这类词的消息根本不是短剧，建出来的「剧」只是广告。两层防线：
//   1. 清洗时剥掉（cleanName 里 stripAdKeywords）：「某剧 百家乐」→「某剧」；
//   2. 判定为垃圾（IsJunkShowName / isJunkTag）：整名就是广告词时不建剧，
//      #百家乐 这类标签也不能当剧名。
//
// 短词（开云/亚游/U投）歧义大（可能是人名），只做整名精确匹配，不做
// 子串剥离；其余 distinctive 的词做子串匹配（和 Python 版一致）。
//
// 用户自加词：数据目录下的 ad_keywords.txt，每行一个，# 开头是注释；
// SetAdKeywordsFile 登记路径后，最多每 10 秒检查一次 mtime，改了不用重启
// （和 Python 版 _AD_EXTRA 同款机制）。

package parser

import (
	"os"
	"sort"
	"strings"
	"sync"
	"time"
)

// adStripKeywords 子串匹配：出现在名字里就剥掉 / 判垃圾。
// 赌博/投注
var adStripKeywords = []string{
	"博彩", "菠菜", "百家乐", "老虎机", "棋牌", "投注", "赔率",
	"彩金", "首存", "返水", "体育投注", "六合彩", "时时彩",
	"太阳城", "新葡京", "金沙娱乐", "威尼斯人", "开元棋牌",
	"bet365", "注册送", "亏损返", "流水彩", "盘总", "包出款", "免费旋转", "免实名",
	// 推广/商务
	"广告投放", "广告合作", "商务合作", "推广合作", "招代理", "招募代理",
	"招商加盟", "加微信", "加vx", "微信号", "联系飞机", "邀请奖励",
	// 机场/VPN 广告
	"机场推荐", "翻墙", "科学上网", "节点订阅", "流量套餐", "专线机场",
	// 诈骗/暴富
	"币圈", "炒币", "合约跟单", "带单", "稳赚", "包赔", "日入", "月入过万",
	"赚钱项目", "投资理财", "高收益",
	// 注意：约炮/援交/包养/外围/上门服务/同城约/裸聊 不在表里——
	// 它们是成人短剧的正当题材（「大学约炮记」「幸福彩票店」是真剧），
	// 不是广告；「彩票」也不在子串表里（见 adExactNames），
	// 免得把「幸福彩票店」「性福彩票店」这类真剧当广告杀掉。
}

// adExactNames 整名精确匹配才算广告（短词/歧义词，不做子串匹配）。
// 「彩票」只认整名：整名就是「彩票」的是广告/分类词，
// 「幸福彩票店」「性福彩票店」是真剧名，不能杀。
var adExactNames = []string{
	"开云", "亚游", "u投", "彩票",
}

var (
	adKeywordsMu      sync.Mutex
	adKeywordsPath    string
	adKeywordsExtra   []string
	adKeywordsMtime   time.Time
	adKeywordsChecked time.Time
)

// SetAdKeywordsFile 登记用户自加广告词文件（数据目录下的 ad_keywords.txt）。
// 文件不存在也行（没有额外词）；路径为空表示不启用。
func SetAdKeywordsFile(path string) {
	adKeywordsMu.Lock()
	defer adKeywordsMu.Unlock()
	adKeywordsPath = path
	adKeywordsExtra = nil
	adKeywordsMtime = time.Time{}
	adKeywordsChecked = time.Time{}
}

// extraAdKeywords 读用户自加词（带 mtime 缓存，最多每 10 秒检查一次）。
func extraAdKeywords() []string {
	adKeywordsMu.Lock()
	defer adKeywordsMu.Unlock()
	if adKeywordsPath == "" {
		return nil
	}
	now := time.Now()
	if now.Sub(adKeywordsChecked) < 10*time.Second && adKeywordsExtra != nil {
		return adKeywordsExtra
	}
	adKeywordsChecked = now
	fi, err := os.Stat(adKeywordsPath)
	if err != nil {
		adKeywordsExtra = nil
		adKeywordsMtime = time.Time{}
		return nil
	}
	if !fi.ModTime().After(adKeywordsMtime) && adKeywordsExtra != nil {
		return adKeywordsExtra
	}
	adKeywordsMtime = fi.ModTime()
	data, err := os.ReadFile(adKeywordsPath)
	if err != nil {
		adKeywordsExtra = nil
		return nil
	}
	var out []string
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		out = append(out, line)
	}
	adKeywordsExtra = out
	return out
}

// isAdKeyword 名字里是否含广告词（子串匹配 + 整名精确匹配 + 用户自加词）。
func isAdKeyword(name string) bool {
	if name == "" {
		return false
	}
	lower := strings.ToLower(name)
	norm := Normalize(name)
	for _, kw := range adStripKeywords {
		if strings.Contains(lower, strings.ToLower(kw)) {
			return true
		}
	}
	for _, kw := range adExactNames {
		if norm == Normalize(kw) {
			return true
		}
	}
	for _, kw := range extraAdKeywords() {
		if strings.Contains(lower, strings.ToLower(kw)) {
			return true
		}
	}
	return false
}

// stripAdKeywords 把名字里的广告词（子串）剥掉，剩下的才是剧名。
// 只剥 distinctive 的词；短词（开云/亚游/U投）不剥，免得误伤真名。
// 关键词全是中文或小写 ASCII，直接 ReplaceAll 即可（中文无大小写）。
// 按长度从长到短剥：先剥「开元棋牌」再剥「棋牌」，否则「开元棋牌」
// 会被「棋牌」先切开，剩「开元」残留。
func stripAdKeywords(s string) string {
	kws := append([]string(nil), adStripKeywords...)
	kws = append(kws, extraAdKeywords()...)
	sort.SliceStable(kws, func(i, j int) bool {
		return len(kws[i]) > len(kws[j])
	})
	for _, kw := range kws {
		if kw != "" && strings.Contains(s, kw) {
			s = strings.ReplaceAll(s, kw, " ")
		}
	}
	return s
}
