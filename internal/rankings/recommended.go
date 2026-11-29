package rankings

import (
	"context"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// Recommended 把全部榜单去重匹配后按名次聚合：同一部剧只出现一次。
//
// 排序：最好名次在前（第 1 名的都在最前面）；最好名次相同时，
// 拿过第 1 名的榜单越多越靠前，再按上榜数、名次总和排。
// limit <= 0 时默认 100 条。
func (s *Service) Recommended(limit int) []RecommendedItem {
	if limit <= 0 {
		limit = 100
	}
	payload := s.Payload()
	agg := make(map[int64]*RecommendedItem)
	for _, b := range payload.Boards {
		for _, it := range b.Items {
			if it.Show == nil || it.Show.ID <= 0 {
				continue
			}
			r, ok := agg[it.Show.ID]
			if !ok {
				r = &RecommendedItem{Show: it.Show, BestRank: it.Rank}
				agg[it.Show.ID] = r
			}
			if it.Rank > 0 && (r.BestRank <= 0 || it.Rank < r.BestRank) {
				r.BestRank = it.Rank
			}
			if it.Rank == 1 {
				r.Top1++
			}
			r.Boards++
			r.RankSum += it.Rank
		}
	}
	out := make([]RecommendedItem, 0, len(agg))
	for _, r := range agg {
		out = append(out, *r)
	}
	sort.SliceStable(out, func(i, j int) bool {
		a, b := out[i], out[j]
		if a.BestRank != b.BestRank {
			return a.BestRank < b.BestRank
		}
		if a.Top1 != b.Top1 {
			return a.Top1 > b.Top1
		}
		if a.Boards != b.Boards {
			return a.Boards > b.Boards
		}
		if a.RankSum != b.RankSum {
			return a.RankSum < b.RankSum
		}
		return a.Show.Name < b.Show.Name
	})
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}

// BoardCover 取某部剧在榜单里的封面图地址（名次最好的那条）。
// 榜单站点的封面可能是相对路径，这里按榜单地址补全；补不全或不是
// http(s) 地址时返回空串。找不到返回 ""。
func (s *Service) BoardCover(showID int64) string {
	if showID <= 0 {
		return ""
	}
	payload := s.Payload()
	bestRank := 0
	best := ""
	for _, b := range payload.Boards {
		for _, it := range b.Items {
			if it.Show == nil || it.Show.ID != showID || it.Cover == "" {
				continue
			}
			if best != "" && bestRank > 0 && it.Rank >= bestRank {
				continue
			}
			u := resolveBoardCover(b.URL, it.Cover)
			if u == "" {
				continue
			}
			bestRank = it.Rank
			best = u
		}
	}
	return best
}

// resolveBoardCover 把榜单封面地址补成绝对地址：相对路径按榜单页地址解析，
// 协议相对（//cdn...）补 https，data: 内联图不要。
func resolveBoardCover(base, cover string) string {
	cover = strings.TrimSpace(cover)
	if cover == "" || strings.HasPrefix(cover, "data:") {
		return ""
	}
	if strings.HasPrefix(cover, "//") {
		cover = "https:" + cover
	}
	u, err := url.Parse(cover)
	if err != nil || u.Scheme == "" {
		if base == "" {
			return ""
		}
		b, err := url.Parse(base)
		if err != nil {
			return ""
		}
		u = b.ResolveReference(u)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return ""
	}
	return u.String()
}

// DownloadBoardCover 把某部剧的榜单封面下载到 coverDir/show-{id}.jpg，
// 成功返回文件路径。榜单封面是站点海报，比视频缩略图更像封面，
// 专门给「本地没有封面」的剧兜底；已有本地封面的剧不会走到这里。
func (s *Service) DownloadBoardCover(ctx context.Context, showID int64, coverDir string) (string, bool) {
	coverURL := s.BoardCover(showID)
	if coverURL == "" {
		return "", false
	}
	cctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(cctx, http.MethodGet, coverURL, nil)
	if err != nil {
		return "", false
	}
	req.Header.Set("User-Agent", "Mozilla/5.0 (Linux; Android 13) AppleWebKit/537.36")
	resp, err := s.client.Do(req)
	if err != nil {
		return "", false
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil || len(raw) < 1024 {
		return "", false
	}
	if ct := http.DetectContentType(raw); !strings.HasPrefix(ct, "image/") {
		return "", false
	}
	if err := os.MkdirAll(coverDir, 0o755); err != nil {
		return "", false
	}
	dst := filepath.Join(coverDir, fmt.Sprintf("show-%d.jpg", showID))
	tmp := dst + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o644); err != nil {
		return "", false
	}
	if err := os.Rename(tmp, dst); err != nil {
		os.Remove(tmp)
		return "", false
	}
	return dst, true
}
