// 站点搜索匹配：用低可信度剧名（疑似词）去五个站点的搜索里找正确名。
//
// 榜单只有约 170 个热门标题，覆盖不了冷门剧；站点的搜索是全库模糊搜索，
// 搜疑似词能返回一批相关剧名，再用相似度验证哪一个是正确名。
// 五个站的搜索方式：
//   - 51短剧 / 黄果短剧：GET /search/video/<关键词>/（HTML 结果页）
//   - 黄桃短剧：GET /search/?q=<关键词>（HTML 结果页）
//   - 黄果短剧榜：GET /search/<关键词>/（HTML 结果页）
//   - 野果短剧：POST https://www.yeguodj.com/api.php/api/search/result
//     （表单 + AES 加密响应，密钥见 yeguoCrypt，来自它前端 JS 的公开配置）
package rankings

import (
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"golang.org/x/net/html"

	"tgdrama/internal/parser"
)

const (
	// searchTimeout 单个站点搜索的超时：搜索页比榜单页大、慢，给 10 秒。
	searchTimeout = 10 * time.Second
	// searchMaxPerSite 每个站点最多取的候选数：只看第一页前几条，
	// 正确名通常排在最前面（实测精确命中时都在第 1 位）。
	searchMaxPerSite = 10
	// searchConcurrency 同时在搜的站点数：礼貌一点，别把人家打烦。
	searchConcurrency = 2
)

// SearchCandidate 站点搜索返回的一个候选剧名。
type SearchCandidate struct {
	Title  string // 站点上的剧名（原文）
	URL    string // 详情页链接
	Source string // 站点 key：yeguo / dj51 / huangguoai / huangtao / huangguo
}

// searchSite 一个可搜的站点：search 负责整次搜索（取结果 + 解析成候选）。
// base 是站点的根地址（末尾不带 /），生产上是固定域名，
// 测试时用 SetSearchBaseURL 指到本地 httptest 服务器。
// HTML 站用 htmlSearch 拼 GET 搜索页；野果用 yeguoSearch 走加密 API。
type searchSite struct {
	key    string
	base   string
	search func(ctx context.Context, client *http.Client, base, query string) []SearchCandidate
}

// htmlSearch GET 搜索页 + HTML 解析的通用封装。
func htmlSearch(urlFor func(base, query string) string, parse func(raw []byte, pageURL string) []SearchCandidate) func(ctx context.Context, client *http.Client, base, query string) []SearchCandidate {
	return func(ctx context.Context, client *http.Client, base, query string) []SearchCandidate {
		pageURL := urlFor(base, query)
		sctx, cancel := context.WithTimeout(ctx, searchTimeout)
		defer cancel()
		raw, err := httpGet(sctx, client, pageURL)
		if err != nil {
			log.Printf("[rankings] 搜索 %s 失败（%q）: %v", pageURL, query, err)
			return nil
		}
		return parse(raw, pageURL)
	}
}

// searchSites 返回全部可搜站点。SetSearchBaseURL 覆盖过的站用覆盖的地址。
func (s *Service) searchSites() []searchSite {
	base := func(key, def string) string {
		if s.searchBaseURLs != nil {
			if b, ok := s.searchBaseURLs[key]; ok {
				return strings.TrimSuffix(b, "/")
			}
		}
		return def
	}
	return []searchSite{
		{
			key:  "yeguo",
			base: base("yeguo", "https://www.yeguodj.com"),
			search: func(ctx context.Context, client *http.Client, base, query string) []SearchCandidate {
				return searchYeguo(ctx, client, base, query)
			},
		},
		{
			key:  "dj51",
			base: base("dj51", "https://51djweb.com"),
			search: htmlSearch(func(b, q string) string {
				return b + "/search/video/" + url.PathEscape(q) + "/"
			}, parseHGSearch),
		},
		{
			key:  "huangguoai",
			base: base("huangguoai", "https://huangguoai.com"),
			search: htmlSearch(func(b, q string) string {
				return b + "/search/video/" + url.PathEscape(q) + "/"
			}, parseHGSearch),
		},
		{
			key:  "huangtao",
			base: base("huangtao", "https://aihuangdou.com"),
			search: htmlSearch(func(b, q string) string {
				return b + "/search/?q=" + url.QueryEscape(q)
			}, parseHuangtaoSearch),
		},
		{
			key:  "huangguo",
			base: base("huangguo", "https://g3vyeo.fmprunmzd.cc"),
			search: htmlSearch(func(b, q string) string {
				return b + "/search/" + url.PathEscape(q) + "/"
			}, parseHuangguoSearch),
		},
	}
}

// SetSearchBaseURL 覆盖一个搜索站点的根地址（key：yeguo / dj51 / huangguoai /
// huangtao / huangguo）。测试时用来把搜索指到本地服务器；生产不用。
func (s *Service) SetSearchBaseURL(key, baseURL string) {
	if s.searchBaseURLs == nil {
		s.searchBaseURLs = make(map[string]string)
	}
	s.searchBaseURLs[key] = baseURL
}

// SearchQuery 从低可信度剧名导出搜索用的疑似词：先剥掉引流话术尾巴，
// 再去装饰后缀（合集/完整版/第 N 集等），取最核心的变体当搜索词。
// 「秘密教学 合集」这类名本身会被 IsJunkShowName 判为垃圾（尾词是分类词），
// 但核心「秘密教学」是真剧名，值得搜；只有核心本身也是垃圾名/分类词
// 的才不搜。返回的是归一化后的核心词（无空格），站点搜索是模糊匹配，
// 直接用它搜即可。
func SearchQuery(name string) string {
	name = reSearchCTATail.ReplaceAllString(name, "")
	// 变体按剥离程度递增，最末一个是最核心的（最短）。
	variants := decoVariants(name)
	if len(variants) == 0 {
		return ""
	}
	core := variants[len(variants)-1]
	if core == "" || parser.IsGenreWord(core) || parser.IsJunkShowName(core) {
		return ""
	}
	return core
}

// reSearchCTATail 搜索前剥掉的引流尾巴：从第一个引流短语起整段不要。
// 只覆盖真实库里出现过的几种（更多最新点这里 / 把想看的剧名发给机器人 /
// 不用加好友 机器人自动开通），避免误伤正常剧名。
var reSearchCTATail = regexp.MustCompile(`(?i)(?:更多最新(?:点这里|点击这里|点此)?|点这里|点击这里|把想看的剧名发给机器人|不用加好友|机器人自动开通).*$`)

// SearchTitles 用疑似词搜全部可搜站点，返回去重后的候选剧名。
// 各站点并发搜（限流 2 个），单个站点失败只记日志，不影响其他站。
// 返回的候选按“出现站点数多 → 排位靠前”排序；Title 为站点上的原文。
func (s *Service) SearchTitles(ctx context.Context, query string) []SearchCandidate {
	query = strings.TrimSpace(query)
	if query == "" {
		return nil
	}
	sites := s.searchSites()
	sem := make(chan struct{}, searchConcurrency)
	var wg sync.WaitGroup
	var mu sync.Mutex
	var all []SearchCandidate
	for _, site := range sites {
		wg.Add(1)
		go func(site searchSite) {
			defer wg.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				return
			}
			cands := site.search(ctx, s.client, site.base, query)
			if len(cands) == 0 {
				return
			}
			for i := range cands {
				cands[i].Source = site.key
			}
			mu.Lock()
			all = append(all, cands...)
			mu.Unlock()
		}(site)
	}
	wg.Wait()
	return dedupeCandidates(all)
}

// dedupeCandidates 按归一化名去重，保留每个候选的全部来源站点。
// 同名候选只留一条，URL 取第一条的；出现站点多的排前面。
func dedupeCandidates(all []SearchCandidate) []SearchCandidate {
	type grouped struct {
		cand  SearchCandidate
		sites map[string]bool
	}
	byNorm := make(map[string]*grouped, len(all))
	var order []string
	for _, c := range all {
		norm := parser.Normalize(c.Title)
		if norm == "" {
			continue
		}
		g, ok := byNorm[norm]
		if !ok {
			g = &grouped{cand: c, sites: map[string]bool{}}
			byNorm[norm] = g
			order = append(order, norm)
		}
		g.sites[c.Source] = true
	}
	out := make([]SearchCandidate, 0, len(byNorm))
	for _, norm := range order {
		g := byNorm[norm]
		// Source 字段放不下多个站，用逗号拼起来，供上层数站点数。
		sites := make([]string, 0, len(g.sites))
		for k := range g.sites {
			sites = append(sites, k)
		}
		sort.Strings(sites)
		g.cand.Source = strings.Join(sites, ",")
		out = append(out, g.cand)
	}
	sort.SliceStable(out, func(i, j int) bool {
		return strings.Count(out[i].Source, ",") > strings.Count(out[j].Source, ",")
	})
	return out
}

// MatchSearchCandidates 在站点搜索的候选里找本地剧名的正确名。
// 评分与榜单反向匹配同口径：完整归一化名精确命中 1.0，去装饰变体精确命中
// 1.0，否则 Dice 二元组相似度；季数必须对得上（decoVariants 不去季数，
// 季数对不上的只会得到一个偏低的 Dice 分，不会直接 1.0）。
// 多站同时返回同一剧名是强验证信号：出现站点数 ≥2 时加 0.1 分（封顶 1.0）。
// 季数保护：本地名与候选的季号对不上（一个有季号、另一个没有，或季号
// 不同）时不加多站分，且分数封顶 0.84——季数对不上绝不能自动改名，
// 只留给设置页的建议，由用户人工判断。
// 返回（最佳候选原文，分数，返回过它的站点 key 列表）。没有候选时分数为 0。
func MatchSearchCandidates(name string, cands []SearchCandidate) (string, float64, []string) {
	norm := parser.Normalize(name)
	if norm == "" || len(cands) == 0 {
		return "", 0, nil
	}
	variants := decoVariants(name)
	localSeason, localHasSeason := seasonOf(norm)
	bestTitle := ""
	bestScore := 0.0
	var bestSites []string
	for _, c := range cands {
		cnorm := parser.Normalize(c.Title)
		if cnorm == "" {
			continue
		}
		score := 0.0
		switch {
		case cnorm == norm:
			score = 1
		default:
			hit := false
			for _, bv := range decoVariants(c.Title) {
				for _, v := range variants {
					if bv == v {
						hit = true
						break
					}
				}
				if hit {
					break
				}
			}
			if hit {
				score = 1
			} else {
				score = diceBigrams(norm, cnorm)
			}
		}
		// 季数保护：季号对不上不加多站分，且封顶 0.84。
		candSeason, candHasSeason := seasonOf(cnorm)
		seasonMismatch := localHasSeason != candHasSeason ||
			(localHasSeason && candHasSeason && localSeason != candSeason)
		if seasonMismatch {
			if score > 0.84 {
				score = 0.84
			}
		} else if score > 0 {
			// 多站验证：同一归一化名出现在 2 个及以上站点，加 0.1 分。
			// 但只有本身已够自动改名（≥0.85）的才能借此冲到 1.0；
			// 本来只是“可能”（<0.85）的，封顶 0.84，仍只做建议——
			// 多站一致能加强建议的可信度，但不能把一个截断名/近似名
			// 直接改成另一部剧，那得用户在设置页确认。
			sites := strings.Split(c.Source, ",")
			if len(sites) >= 2 {
				base := score
				score += 0.1
				if score > 1 {
					score = 1
				}
				if base < 0.85 && score > 0.84 {
					score = 0.84
				}
			}
		}
		if score > bestScore {
			bestScore = score
			bestTitle = c.Title
			bestSites = strings.Split(c.Source, ",")
		}
	}
	return bestTitle, bestScore, bestSites
}

// diceBigrams 两个归一化名之间的 Dice 二元组相似度，
// 与榜单反向匹配同口径：长度差太大（> max(3, len/3)）直接 0 分。
func diceBigrams(a, b string) float64 {
	ar, br := []rune(a), []rune(b)
	if abs(len(ar)-len(br)) > maxInt(3, len(ar)/3) {
		return 0
	}
	return diceGrams(bigrams(a), len(ar), bigrams(b), len(br))
}

// reSeasonAny 名字里任意位置的季号（「第二季」「第2季」「第十一季」）。
var reSeasonAny = regexp.MustCompile(`第?([0-9一二三四五六七八九十百]{1,3})季`)

// seasonOf 从归一化名里取季号（阿拉伯数字），没有季号返回 false。
// 中文数字只处理 1–99（「十一」=11，「二十」=20，「二十一」=21），
// 超过范围或无法解析的当作没有季号（不影响匹配，只是不做季数保护）。
func seasonOf(norm string) (int, bool) {
	m := reSeasonAny.FindStringSubmatch(norm)
	if m == nil {
		return 0, false
	}
	if n, err := strconv.Atoi(m[1]); err == nil && n >= 1 && n <= 99 {
		return n, true
	}
	if n, ok := chineseNumeral(m[1]); ok && n >= 1 && n <= 99 {
		return n, true
	}
	return 0, false
}

var chineseDigit = map[rune]int{
	'一': 1, '二': 2, '三': 3, '四': 4, '五': 5,
	'六': 6, '七': 7, '八': 8, '九': 9,
}

// chineseNumeral 把 1–99 的中文数字转成 int（「十」=10，「十一」=11，
// 「二十」=20，「二十一」=21）。「百」及更复杂的写法不支持。
func chineseNumeral(s string) (int, bool) {
	runes := []rune(s)
	if len(runes) == 0 || len(runes) > 3 {
		return 0, false
	}
	if len(runes) == 1 {
		if runes[0] == '十' {
			return 10, true
		}
		n, ok := chineseDigit[runes[0]]
		return n, ok
	}
	// 两字：十X / X十
	if len(runes) == 2 {
		if runes[0] == '十' {
			n, ok := chineseDigit[runes[1]]
			return 10 + n, ok
		}
		if runes[1] == '十' {
			n, ok := chineseDigit[runes[0]]
			return n * 10, ok
		}
		return 0, false
	}
	// 三字：X十Y
	if runes[1] == '十' {
		a, ok1 := chineseDigit[runes[0]]
		b, ok2 := chineseDigit[runes[2]]
		if !ok1 || !ok2 {
			return 0, false
		}
		return a*10 + b, true
	}
	return 0, false
}

// ---------- 野果搜索（加密 API） ----------

// yeguoCrypt 野果前端 JS（_nuxt/BIgYouz_.js）里的公开加密配置：
// AES-128-CBC + Pkcs7，key/iv 各 16 字节 ASCII。这是它发给每个访客浏览器的
// 客户端配置，不是账号密钥；前端升级换了密钥时这里要跟着换（搜索会记
// 一条“解密失败”的日志，届时再从新版 JS 里取）。
const (
	yeguoCryptKey = "2acf7e91e9864673"
	yeguoCryptIV  = "1c29882d3ddfcfd6"
)

// yeguoAPIForm 野果搜索接口的表单字段（它前端 JS 里 Ld 的默认值，
// 外加一个空 token；未登录也能搜）。
func yeguoAPIForm(query string) url.Values {
	v := url.Values{}
	v.Set("bundleId", "com.pwa.mater")
	v.Set("version", "1.3.2")
	v.Set("oauth_type", "web")
	v.Set("language", "zh")
	v.Set("via", "pwa")
	v.Set("oauth_id", "7d05538c4b8a5e74e82f93c0dab0163c")
	v.Set("token", "")
	v.Set("trace_id", "7d05538c4b8a5e74e82f93c0dab0163c")
	v.Set("keyword", query)
	return v
}

// searchYeguo 野果搜索：POST 表单到加密 API，解密 data 后取 list[].title。
// 接口地址是 base + /api.php/api/search/result（它前端的 baseURL 是
// https://www.yeguodj.com/api.php，再拼 /api/search/result）。
// 返回的 data 是 AES 加密的 base64（空格要先换回 +，再解）。
func searchYeguo(ctx context.Context, client *http.Client, base, query string) []SearchCandidate {
	apiURL := strings.TrimSuffix(base, "/") + "/api.php/api/search/result"
	sctx, cancel := context.WithTimeout(ctx, searchTimeout)
	defer cancel()
	req, err := http.NewRequestWithContext(sctx, http.MethodPost, apiURL,
		strings.NewReader(yeguoAPIForm(query).Encode()))
	if err != nil {
		return nil
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json, text/plain, */*")
	req.Header.Set("Referer", "https://yeguodj.com/search/")
	req.Header.Set("Origin", "https://yeguodj.com")
	resp, err := client.Do(req)
	if err != nil {
		log.Printf("[rankings] 搜索 yeguo 失败（%q）: %v", query, err)
		return nil
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		log.Printf("[rankings] 搜索 yeguo 失败（%q）: HTTP %d", query, resp.StatusCode)
		return nil
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return nil
	}
	var env struct {
		ErrCode int    `json:"errcode"`
		Data    string `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.ErrCode != 0 {
		log.Printf("[rankings] 搜索 yeguo 返回异常（%q）: errcode=%d unmarshal=%v", query, env.ErrCode, err)
		return nil
	}
	plain, err := yeguoDecrypt(env.Data)
	if err != nil {
		log.Printf("[rankings] 搜索 yeguo 解密失败（%q）: %v", query, err)
		return nil
	}
	var payload struct {
		Data struct {
			List []struct {
				ID    int    `json:"id"`
				Title string `json:"title"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		return nil
	}
	out := make([]SearchCandidate, 0, len(payload.Data.List))
	for _, it := range payload.Data.List {
		if len(out) >= searchMaxPerSite {
			break
		}
		title := cleanRankTitle(it.Title)
		if title == "" {
			continue
		}
		out = append(out, SearchCandidate{
			Title: title,
			URL:   fmt.Sprintf("https://yeguodj.com/drama/detail/%d/", it.ID),
		})
	}
	return out
}

// yeguoDecrypt 解野果 API 的 data：base64（空格换回 +）→
// AES-128-CBC（key/iv 见 yeguoCryptKey/yeguoCryptIV）→ Pkcs7 去填充。
func yeguoDecrypt(data string) ([]byte, error) {
	raw, err := base64.StdEncoding.DecodeString(strings.ReplaceAll(data, " ", "+"))
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher([]byte(yeguoCryptKey))
	if err != nil {
		return nil, err
	}
	if len(raw) == 0 || len(raw)%aes.BlockSize != 0 {
		return nil, fmt.Errorf("密文长度不对：%d", len(raw))
	}
	out := make([]byte, len(raw))
	cipher.NewCBCDecrypter(block, []byte(yeguoCryptIV)).CryptBlocks(out, raw)
	// Pkcs7 去填充。
	n := len(out)
	if n == 0 {
		return nil, fmt.Errorf("解密后为空")
	}
	pad := int(out[n-1])
	if pad < 1 || pad > aes.BlockSize || pad > n {
		return nil, fmt.Errorf("填充不对：%d", pad)
	}
	for _, b := range out[n-pad:] {
		if int(b) != pad {
			return nil, fmt.Errorf("填充不对")
		}
	}
	return out[:n-pad], nil
}

// ---------- 各站搜索结果解析 ----------

// parseHGSearch 51短剧 / 黄果短剧（同一套 hg 模板）的搜索页：
// 结果在 .hg-search-results .hg-card-grid 里，每条是 .hg-drama-card，
// 标题在 data-track-title，链接在封面/标题 a[href]。
func parseHGSearch(raw []byte, pageURL string) []SearchCandidate {
	doc, err := parseHTMLDoc(raw)
	if err != nil {
		return nil
	}
	// 先定位搜索结果区，避免把页面其他位置的剧卡也算进来。
	root := doc
	if box := findFirst(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "hg-search-results")
	}); box != nil {
		root = box
	}
	nodes := collect(root, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "hg-drama-card")
	})
	out := make([]SearchCandidate, 0, len(nodes))
	for _, n := range nodes {
		if len(out) >= searchMaxPerSite {
			break
		}
		title := strings.TrimSpace(attr(n, "data-track-title"))
		if title == "" {
			if h := findFirst(n, func(x *html.Node) bool {
				return x.Type == html.ElementNode && hasClass(x, "hg-drama-card__title")
			}); h != nil {
				title = strings.TrimSpace(textOf(h))
			}
		}
		title = cleanRankTitle(title)
		if title == "" {
			continue
		}
		link := findFirst(n, func(x *html.Node) bool {
			return x.Type == html.ElementNode && x.Data == "a" && attr(x, "href") != ""
		})
		out = append(out, SearchCandidate{Title: title, URL: absURL(pageURL, attr(link, "href"))})
	}
	return out
}

// parseHuangtaoSearch 黄桃短剧的搜索页：每条是 article.drama-card，
// 标题在 <a href="/drama/<id>/"><h3>标题</h3></a> 里。
func parseHuangtaoSearch(raw []byte, pageURL string) []SearchCandidate {
	doc, err := parseHTMLDoc(raw)
	if err != nil {
		return nil
	}
	nodes := collect(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && n.Data == "article" && hasClass(n, "drama-card")
	})
	out := make([]SearchCandidate, 0, len(nodes))
	for _, n := range nodes {
		if len(out) >= searchMaxPerSite {
			break
		}
		// 标题在 h3 里；链接取第一个 /drama/（封面链和标题链都指向同一部剧）。
		// 注意：封面 <a> 在标题 <a> 前面，先找 a 再找里面的 h3 会扑空。
		h := findFirst(n, func(x *html.Node) bool {
			return x.Type == html.ElementNode && x.Data == "h3"
		})
		title := cleanRankTitle(textOf(h))
		if title == "" {
			continue
		}
		a := findFirst(n, func(x *html.Node) bool {
			return x.Type == html.ElementNode && x.Data == "a" &&
				strings.HasPrefix(attr(x, "href"), "/drama/")
		})
		if a == nil {
			continue
		}
		out = append(out, SearchCandidate{Title: title, URL: absURL(pageURL, attr(a, "href"))})
	}
	return out
}

// parseHuangguoSearch 黄果短剧榜的搜索页：每条结果的标题在
// <div class="sr-b"><h2><a href="/detail/<id>/">标题</a></h2> 里。
func parseHuangguoSearch(raw []byte, pageURL string) []SearchCandidate {
	doc, err := parseHTMLDoc(raw)
	if err != nil {
		return nil
	}
	nodes := collect(doc, func(n *html.Node) bool {
		return n.Type == html.ElementNode && hasClass(n, "sr-b")
	})
	out := make([]SearchCandidate, 0, len(nodes))
	for _, n := range nodes {
		if len(out) >= searchMaxPerSite {
			break
		}
		h := findFirst(n, func(x *html.Node) bool {
			return x.Type == html.ElementNode && x.Data == "h2"
		})
		if h == nil {
			continue
		}
		a := findFirst(h, func(x *html.Node) bool {
			return x.Type == html.ElementNode && x.Data == "a" && attr(x, "href") != ""
		})
		title := cleanRankTitle(textOf(a))
		if title == "" {
			continue
		}
		out = append(out, SearchCandidate{Title: title, URL: absURL(pageURL, attr(a, "href"))})
	}
	return out
}
