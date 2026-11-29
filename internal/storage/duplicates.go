package storage

import (
	"regexp"
	"sort"
	"strings"
	"unicode/utf8"
)

// DuplicatePair 一对疑似同一部剧的分剧：一个名字是另一个名字的前缀，
// 常见于「标签定名」与「容器定名」不一致（上门瑜伽老师 /
// 上门瑜伽老师 当着我面骑了我老公）。from 是建议被并掉的一方
// （集数少的那部），to 是保留的一方。
type DuplicatePair struct {
	FromID   int64  `json:"from_show_id"`
	FromName string `json:"from_name"`
	FromEps  int    `json:"from_episodes"`
	ToID     int64  `json:"to_show_id"`
	ToName   string `json:"to_name"`
	ToEps    int    `json:"to_episodes"`
	Reason   string `json:"reason"`
}

// reDupSeasonSuffix 仅差一个季号的算不同季，不算分剧：
// 「有五个姐姐的我」与「有五个姐姐的我 第二季」是两部剧，不建议合并。
var reDupSeasonSuffix = regexp.MustCompile(`^(.*?)\s*第[0-9一二三四五六七八九十百]{1,2}季$`)

// reDupVersionTail 余下部分以版本词结尾的是不同版本，不算分剧：
// 「爱情公寓」与「爱情公寓香蕉版本」是两个版本，不建议合并。
var reDupVersionTail = regexp.MustCompile(`(?:漫剧|魔改|原创|版|版本|重制版?)$`)

// FindDuplicateCandidates 找出所有「一个名字是另一个名字前缀」的分剧对，
// 按两部剧集数之和倒序。只做名字比较，不读来源、不改库。
func (d *DB) FindDuplicateCandidates() ([]DuplicatePair, error) {
	rows, err := d.db.Query(`
SELECT s.id, s.name, s.norm_name, (SELECT COUNT(*) FROM episodes e WHERE e.show_id = s.id)
FROM shows s WHERE s.hidden = 0 ORDER BY s.norm_name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	type show struct {
		id   int64
		name string
		norm string
		eps  int
	}
	var list []show
	for rows.Next() {
		var s show
		if err := rows.Scan(&s.id, &s.name, &s.norm, &s.eps); err != nil {
			return nil, err
		}
		list = append(list, s)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}

	var pairs []DuplicatePair
	for i := 0; i < len(list); i++ {
		for j := i + 1; j < len(list); j++ {
			a, b := list[i], list[j]
			shorter, longer := a, b
			if utf8.RuneCountInString(a.norm) > utf8.RuneCountInString(b.norm) {
				shorter, longer = b, a
			}
			if utf8.RuneCountInString(shorter.norm) < 4 {
				continue
			}
			if !strings.HasPrefix(longer.norm, shorter.norm) {
				continue
			}
			// 仅差一个季号的是不同季，不建议合并。
			if m := reDupSeasonSuffix.FindStringSubmatch(longer.norm); m != nil && m[1] == shorter.norm {
				continue
			}
			// 仅差一个版本词的是不同版本，不建议合并。
			if rest := strings.TrimSpace(longer.norm[len(shorter.norm):]); reDupVersionTail.MatchString(rest) {
				continue
			}
			from, to := shorter, longer
			if shorter.eps > longer.eps {
				from, to = longer, shorter
			}
			pairs = append(pairs, DuplicatePair{
				FromID: from.id, FromName: from.name, FromEps: from.eps,
				ToID: to.id, ToName: to.name, ToEps: to.eps,
				Reason: "名字前缀相同",
			})
		}
	}
	sort.Slice(pairs, func(i, j int) bool {
		ti, tj := pairs[i].FromEps+pairs[i].ToEps, pairs[j].FromEps+pairs[j].ToEps
		if ti != tj {
			return ti > tj
		}
		return pairs[i].FromName < pairs[j].FromName
	})
	if len(pairs) > 100 {
		pairs = pairs[:100]
	}
	if pairs == nil {
		pairs = []DuplicatePair{}
	}
	return pairs, nil
}
