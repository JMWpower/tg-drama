package storage

import (
	"sort"
	"strings"
	"sync"

	"github.com/mozillazg/go-pinyin"

	"tgdrama/internal/parser"
)

// pinyinCache 剧名归一化形式 → 读音组合：搜索时每部剧都要算一次拼音，
// 多音字展开很贵（单次模糊搜索约 150ms 大都花在这里），按名字缓存后
// 第一次搜完就全热了。同一归一化名字读音必然相同，无需失效。
var pinyinCache sync.Map // string -> []pinyinForm

func pinyinVariantsCached(nameNorm string) []pinyinForm {
	if v, ok := pinyinCache.Load(nameNorm); ok {
		return v.([]pinyinForm)
	}
	forms := pinyinVariants(nameNorm)
	pinyinCache.Store(nameNorm, forms)
	return forms
}

// WarmPinyinCache 后台预热拼音缓存：启动就绪后把全库剧名算一遍，
// 让用户第一次搜索也不用等（否则第一次模糊搜索要现算全部剧名约 150ms）。
func (d *DB) WarmPinyinCache() {
	rows, err := d.db.Query(`SELECT DISTINCT norm_name FROM shows WHERE norm_name <> ''`)
	if err != nil {
		return
	}
	defer rows.Close()
	for rows.Next() {
		var norm string
		if err := rows.Scan(&norm); err != nil {
			continue
		}
		pinyinVariantsCached(norm)
	}
}

// 搜索升级：精确子串命中仍走原来的 SQL（快、顺序不变），
// 拼音/首字母/错字再走内存模糊匹配补齐。
//
// 匹配优先级（分越高越靠前）：
//  1. 剧名原文包含关键词（100）
//  2. 全拼包含关键词，如 changye → 长夜微光（90）
//  3. 首字母等于/前缀，如 cywg、cy → 长夜微光（85）
//  4. 关键词是全拼或剧名的子序列，如 cye → 长夜微光（70）
//  5. 错一两个字：剧名或全拼的编辑距离 ≤2（60 起，按距离扣分）
//
// 多音字只取第一读音（go-pinyin 默认），个别读音不准的剧名
// 可能搜不到全拼，但原文子串与首字母两条路不受影响。

// SearchShows 本地数据库实时搜索，不访问 Telegram。
// 先 SQL 精确匹配，再用拼音/模糊匹配补齐到 limit 条。
func (d *DB) SearchShows(keyword string, limit int) ([]*Show, error) {
	if limit <= 0 {
		limit = 30
	}
	exact, err := d.searchShowsExact(keyword, limit)
	if err != nil {
		return nil, err
	}
	if len(exact) >= limit {
		return exact, nil
	}
	seen := make(map[int64]bool, len(exact))
	for _, s := range exact {
		seen[s.ID] = true
	}
	extra, err := d.searchShowsFuzzy(keyword, limit-len(exact), seen)
	if err != nil {
		return nil, err
	}
	return append(exact, extra...), nil
}

// searchShowsExact 原来的 SQL 子串搜索（关键词里的 % _ 已转义）。
func (d *DB) searchShowsExact(keyword string, limit int) ([]*Show, error) {
	rows, err := d.db.Query(showSelectSQL+searchShowWhere+`
  AND s.name LIKE ? ESCAPE '\'
ORDER BY s.updated_at DESC LIMIT ?`, "%"+escapeLike(keyword)+"%", limit)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return d.collectShows(rows)
}

// searchShowsFuzzy 对全部可播剧名做拼音/模糊评分，取前 limit 条（跳过 seen）。
// 注意：搜索要能找到被隐藏的单集条目（列表里摘掉、搜索仍可见），
// 所以这里用 searchShowWhere（只要求可播），不加 hidden 过滤。
// 快路径：先只拉 id/名字/更新时间做评分（不带每集统计子查询），
// 再一次 IN 查询取中选者的完整记录——全量拉完整行要多花约 100ms。
func (d *DB) searchShowsFuzzy(keyword string, limit int, seen map[int64]bool) ([]*Show, error) {
	q := parser.Normalize(keyword)
	if q == "" || limit <= 0 {
		return nil, nil
	}
	rows, err := d.db.Query(`
SELECT s.id, s.name, s.updated_at FROM shows s` + searchShowWhere + ` ORDER BY s.updated_at DESC`)
	if err != nil {
		return nil, err
	}
	type cand struct {
		id      int64
		name    string
		updated int64
	}
	var cands []cand
	for rows.Next() {
		var c cand
		if err := rows.Scan(&c.id, &c.name, &c.updated); err != nil {
			rows.Close()
			return nil, err
		}
		cands = append(cands, c)
	}
	rows.Close()
	if err := rows.Err(); err != nil {
		return nil, err
	}
	type scored struct {
		c     cand
		score int
	}
	var ranked []scored
	for _, c := range cands {
		if seen[c.id] {
			continue
		}
		if score := searchScore(c.name, q); score > 0 {
			ranked = append(ranked, scored{c, score})
		}
	}
	sort.SliceStable(ranked, func(i, j int) bool {
		if ranked[i].score != ranked[j].score {
			return ranked[i].score > ranked[j].score
		}
		return ranked[i].c.updated > ranked[j].c.updated
	})
	if len(ranked) > limit {
		ranked = ranked[:limit]
	}
	if len(ranked) == 0 {
		return nil, nil
	}
	// 一次 IN 查询取完整记录（批量填标签），再按评分顺序排回去
	placeholders := make([]string, len(ranked))
	args := make([]any, len(ranked))
	for i, r := range ranked {
		placeholders[i] = "?"
		args[i] = r.c.id
	}
	full, err := d.db.Query(showSelectSQL+searchShowWhere+`
  AND s.id IN (`+strings.Join(placeholders, ",")+`)`, args...)
	if err != nil {
		return nil, err
	}
	shows, err := d.collectShows(full)
	if err != nil {
		return nil, err
	}
	byID := make(map[int64]*Show, len(shows))
	for _, s := range shows {
		byID[s.ID] = s
	}
	out := make([]*Show, 0, len(ranked))
	for _, r := range ranked {
		if s, ok := byID[r.c.id]; ok {
			out = append(out, s)
		}
	}
	return out, nil
}

// searchScore 剧名与归一化后关键词的匹配分，0 = 不匹配。
func searchScore(name, q string) int {
	nameNorm := parser.Normalize(name)
	if nameNorm == "" || q == "" {
		return 0
	}
	if strings.Contains(nameNorm, q) {
		return 100
	}
	best := 0
	variants := pinyinVariantsCached(nameNorm)
	for _, v := range variants {
		if strings.Contains(v.full, q) {
			best = max(best, 90)
		}
		if v.initials == q || strings.HasPrefix(v.initials, q) {
			best = max(best, 85)
		}
		if isSubsequence(q, v.full) {
			best = max(best, 70)
		}
	}
	if isSubsequence(q, nameNorm) {
		best = max(best, 70)
	}
	// 错字容忍：查询太短时编辑距离太容易误伤（如单字），只对 3 字以上放行
	qr := []rune(q)
	if len(qr) < 3 {
		return best
	}
	if dist := levenshtein(nameNorm, q); dist > 0 && dist <= 2 && dist*3 <= len(qr) {
		best = max(best, 60-dist*10)
	}
	for _, v := range variants {
		if dist := levenshtein(v.full, q); dist > 0 && dist <= 2 && dist*3 <= len(qr) {
			best = max(best, 55-dist*10)
		}
	}
	return best
}

// pinyinForm 剧名的一种读音组合：全拼（无声调）与首字母串，
// 如 "长夜微光" → {"changyeweiguang", "cywg"}。
// 非汉字按原字符保留（数字、英文名照常用法）。
type pinyinForm struct {
	full     string
	initials string
}

// pinyinVariants 枚举剧名的读音组合：多音字会展开（如 长 → chang/zhang）。
// 组合数上限定在 512 以内防爆炸，超了就只留每字的第一读音——
// 剧名一般只有 1~2 个多音字，实际组合数很小。
func pinyinVariants(nameNorm string) []pinyinForm {
	args := pinyin.NewArgs()
	args.Style = pinyin.Normal
	args.Heteronym = true
	groups := pinyin.Pinyin(nameNorm, args)
	forms := []pinyinForm{{}}
	for _, group := range groups {
		uniq := group[:0]
		seen := map[string]bool{}
		for _, syl := range group {
			if syl != "" && !seen[syl] {
				seen[syl] = true
				uniq = append(uniq, syl)
			}
		}
		if len(uniq) == 0 {
			continue
		}
		if len(forms)*len(uniq) > 512 {
			uniq = uniq[:1]
		}
		var next []pinyinForm
		for _, f := range forms {
			for _, syl := range uniq {
				initial := ""
				for _, r := range syl {
					initial = string(r)
					break
				}
				next = append(next, pinyinForm{f.full + syl, f.initials + initial})
			}
		}
		forms = next
	}
	return forms
}

// isSubsequence 短串 q 是否按顺序出现在长串 s 里（不要求连续）。
func isSubsequence(q, s string) bool {
	qr := []rune(q)
	sr := []rune(s)
	j := 0
	for _, r := range sr {
		if j < len(qr) && r == qr[j] {
			j++
		}
	}
	return j == len(qr)
}

// levenshtein  rune 级编辑距离（查询与剧名都很短，直接算全表即可）。
func levenshtein(a, b string) int {
	ar := []rune(a)
	br := []rune(b)
	if len(ar) == 0 {
		return len(br)
	}
	if len(br) == 0 {
		return len(ar)
	}
	prev := make([]int, len(br)+1)
	for j := range prev {
		prev[j] = j
	}
	for i := 1; i <= len(ar); i++ {
		cur := make([]int, len(br)+1)
		cur[0] = i
		for j := 1; j <= len(br); j++ {
			cost := 1
			if ar[i-1] == br[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev = cur
	}
	return prev[len(br)]
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}
