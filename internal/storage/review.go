// Package storage 补充：剧名可信度评估与手动匹配队列。
package storage

import (
	"database/sql"
	"errors"

	"tgdrama/internal/parser"
)

// ReviewStatePending 待手动匹配：可信度低于阈值、榜单也匹配不上。
const ReviewStatePending = "pending"

// ReviewStateConfirmed 用户确认剧名无误：不再自动入队。
const ReviewStateConfirmed = "confirmed"

// ReviewStateDismissed 用户判定为垃圾：不再自动入队，配合 hidden=1 一起隐藏。
const ReviewStateDismissed = "dismissed"

// ShowNameStats 评估剧名可信度用的聚合证据（一次 GROUP BY 取回全库）。
type ShowNameStats struct {
	ShowID   int64
	Name     string
	Sources  int // 来源条数
	Chats    int // 涉及频道数
	Episodes int // 集数（episode_no >= 1 的去重集号）
	// Confidence/ReviewState 是当前值：评估只写变化了的，避免每次重写全库。
	Confidence  int
	ReviewState string
}

// ListShowNameStats 返回全部未确认/未忽略的剧的聚合证据。
// 'confirmed'/'dismissed' 是用户的明确决定，评估不再碰它们。
func (d *DB) ListShowNameStats() ([]ShowNameStats, error) {
	rows, err := d.db.Query(`
SELECT s.id, s.name,
COUNT(DISTINCT src.id) AS sources,
COUNT(DISTINCT src.chat_id) AS chats,
COUNT(DISTINCT CASE WHEN e.episode_no >= 1 THEN e.episode_no END) AS episodes,
s.confidence, s.review_state
FROM shows s
LEFT JOIN episodes e ON e.show_id = s.id
LEFT JOIN sources src ON src.episode_id = e.id
WHERE s.review_state IN ('', 'pending')
GROUP BY s.id, s.name`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ShowNameStats
	for rows.Next() {
		var st ShowNameStats
		if err := rows.Scan(&st.ShowID, &st.Name, &st.Sources, &st.Chats, &st.Episodes, &st.Confidence, &st.ReviewState); err != nil {
			return nil, err
		}
		out = append(out, st)
	}
	return out, rows.Err()
}

// TitleEvidence 返回「来源文案里有《》/容器或 #标签 与当前剧名一致」的剧。
// 复用 RecomputeHiddenShows 的 identifiedShowsFor：只给候选剧解析文案，
// 而不是全库每条 caption 都 Parse 一遍。
func (d *DB) TitleEvidence(ids []int64) (map[int64]bool, error) {
	if len(ids) == 0 {
		return map[int64]bool{}, nil
	}
	m := make(map[int64]bool, len(ids))
	for _, id := range ids {
		m[id] = true
	}
	titled, _, err := d.identifiedShowsFor(m)
	if err != nil {
		return nil, err
	}
	return titled, nil
}

// SetShowConfidence 写回一部剧的可信度与匹配状态。
// 出队（reviewState 为 ” 或 'confirmed'）时同时清掉站点搜索的建议，
// 建议只对还在队列里的剧有意义。
func (d *DB) SetShowConfidence(id int64, confidence int, reviewState string) error {
	if confidence < 0 {
		confidence = 0
	}
	if confidence > 100 {
		confidence = 100
	}
	if reviewState == "" || reviewState == ReviewStateConfirmed {
		_, err := d.db.Exec(`UPDATE shows SET confidence =?, review_state =?, suggestion = '', suggestion_score = 0 WHERE id =?`,
			confidence, reviewState, id)
		return err
	}
	_, err := d.db.Exec(`UPDATE shows SET confidence =?, review_state =? WHERE id =?`,
		confidence, reviewState, id)
	return err
}

// SetShowSuggestion 保存站点搜索匹配给出的建议（疑似正确名 + 相似度）。
// 只有还在队列里的剧才保存；建议被用户采纳/确认/忽略后由 RenameShow /
// SetShowConfidence / DismissShowReview 清掉。
func (d *DB) SetShowSuggestion(id int64, suggestion string, score float64) error {
	if score < 0 {
		score = 0
	}
	if score > 1 {
		score = 1
	}
	_, err := d.db.Exec(`UPDATE shows SET suggestion =?, suggestion_score =? WHERE id =? AND review_state = 'pending'`,
		suggestion, score, id)
	return err
}

// RenameShow 把一部剧改名成榜单/用户给出的正确名。
// 旧名记进别名表：今后同名来源直接归到这部剧，不会再新建分剧。
// 新名已是另一部剧时返回 false（不自动改名，留给用户在网页上合并）。
// 改名即“新名已验证”（榜单/站点/用户三方任一确认），所以 review_state
// 置为 'confirmed'：下次启动评估不再把它打回队列，否则两字名这类
// 天生低可信度的剧每次重启都会被重新入队、反复改名。
func (d *DB) RenameShow(id int64, newName string) (bool, error) {
	norm := parser.Normalize(newName)
	if norm == "" {
		return false, errors.New("剧名不能为空")
	}
	var existing int64
	err := d.db.QueryRow(`SELECT id FROM shows WHERE norm_name =?`, norm).Scan(&existing)
	if err != nil && !errors.Is(err, sql.ErrNoRows) {
		return false, err
	}
	if err == nil && existing != id {
		return false, nil
	}
	var oldName, oldNorm string
	if err := d.db.QueryRow(`SELECT name, norm_name FROM shows WHERE id =?`, id).Scan(&oldName, &oldNorm); err != nil {
		return false, err
	}
	tx, err := d.db.Begin()
	if err != nil {
		return false, err
	}
	defer func() { _ = tx.Rollback() }()
	if _, err := tx.Exec(`UPDATE shows SET name =?, norm_name =?, confidence = 90, review_state = ?, suggestion = '', suggestion_score = 0 WHERE id =?`,
		newName, norm, ReviewStateConfirmed, id); err != nil {
		return false, err
	}
	if oldNorm != "" && oldNorm != norm {
		if err := setShowAlias(tx, oldNorm, oldName, id); err != nil {
			return false, err
		}
	}
	if err := tx.Commit(); err != nil {
		return false, err
	}
	return true, nil
}

// ReviewQueueEntry 手动匹配队列里的一条：剧 + 来源数 + 站点搜索的建议。
type ReviewQueueEntry struct {
	Show            *Show
	Sources         int
	Suggestion      string
	SuggestionScore float64
}

// ListReviewQueue 待手动匹配的全部剧：可信度最低的在前。
func (d *DB) ListReviewQueue() ([]ReviewQueueEntry, error) {
	rows, err := d.db.Query(`
SELECT ` + showBaseColumns + `,
(SELECT COUNT(*) FROM sources src
JOIN episodes e ON e.id = src.episode_id WHERE e.show_id = s.id) AS sources,
s.suggestion, s.suggestion_score
FROM shows s
WHERE s.review_state = 'pending'
ORDER BY s.confidence ASC, s.id ASC`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var out []ReviewQueueEntry
	for rows.Next() {
		// 不能直接用 scanShow：它只扫 12 列基础字段，而这里多了 sources、
		// suggestion、suggestion_score 三列；列数对不上时 sql.Rows.Scan
		// 会报错，所以这里把 15 列一次扫完。
		var e ReviewQueueEntry
		s := &Show{Tags: []string{}}
		if err := rows.Scan(&s.ID, &s.Name, &s.NormName, &s.CoverPath, &s.Intro, &s.Status,
			&s.CreatedAt, &s.UpdatedAt, &s.Confidence, &s.ReviewState, &s.EpCount, &s.EpLatest, &e.Sources, &e.Suggestion, &e.SuggestionScore); err != nil {
			return nil, err
		}
		e.Show = s
		out = append(out, e)
	}
	return out, rows.Err()
}

// CountReviewQueue 待手动匹配的剧数（设置按钮上的角标用）。
func (d *DB) CountReviewQueue() (int, error) {
	var n int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM shows WHERE review_state = 'pending'`).Scan(&n)
	return n, err
}

// DismissShowReview 用户判定这部剧是垃圾：不再自动入队，并从列表隐藏。
// hidden=1 的重置在 RecomputeHiddenShows 里会跳过 dismissed 的剧，
// 所以这次隐藏是粘性的，不会被下次启动恢复；同时清掉站点搜索的建议。
func (d *DB) DismissShowReview(id int64) error {
	_, err := d.db.Exec(`UPDATE shows SET review_state = 'dismissed', hidden = 1, suggestion = '', suggestion_score = 0 WHERE id =?`, id)
	return err
}
