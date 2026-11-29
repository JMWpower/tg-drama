// 成人内容标签：短剧文案或文件名里出现这些词，即视为带成人内容标签。
//
// 入库守卫用：成人短剧频道里连续多条内容都没有这类标签，说明频道内容
// 可能已变味（换号/改行/被盗用），应停止采集。词表故意放得宽（激情/
// 欲望/诱惑这类 romance 剧常用词也算），宁可把一条内容算成有标签，
// 也不让正常频道因为换了种标签写法就被误关。

package parser

import "strings"

// adultMarkers 成人内容标签词（匹配时不区分大小写，中文词不受影响）。
var adultMarkers = []string{
	"成人", "擦边", "伦理", "偷情", "出轨", "绿帽", "ntr", "熟女", "少妇",
	"人妻", "约炮", "援交", "包养", "做爱", "性爱", "内射", "调教", "欲望",
	"激情", "诱惑", "里番", "色情", "乱伦", "偷窥", "偷拍", "自慰", "口交",
	"强奸", "迷奸",
}

// HasAdultMarker 文案或文件名是否带成人内容标签。
func HasAdultMarker(text string) bool {
	if strings.TrimSpace(text) == "" {
		return false
	}
	lower := strings.ToLower(text)
	for _, m := range adultMarkers {
		if strings.Contains(lower, m) {
			return true
		}
	}
	return false
}

// IsAdultChannelName 频道名是否带成人标记：频道名是频道自己的宣言，
// 名字带成人词（29 词表 + 成人短剧圈的品牌词黄果/黄豆）即视为成人频道，
// 成人门直接通过，不再查内容。
func IsAdultChannelName(name string) bool {
	if HasAdultMarker(name) {
		return true
	}
	for _, m := range []string{"黄果", "黄豆"} {
		if strings.Contains(name, m) {
			return true
		}
	}
	return false
}
