package storage

import (
	"database/sql"
)

// AverageSourcesPerEnabledChat 已启用频道平均每频道入库条数（入库守卫用：
// 某频道消息数明显多出这个均值时视为异常）。excludeChatID 是正在检查的频道，
// 不计入均值（拿本频道跟同伴比）；没有任何其他已入库的启用频道时返回 0，
// 调用方看到 0 应跳过消息数检查（没有可比的基线）。每次现算，频道多了自动跟着变。
func (d *DB) AverageSourcesPerEnabledChat(excludeChatID int64) (float64, error) {
	var avg sql.NullFloat64
	err := d.db.QueryRow(`SELECT AVG(cnt) FROM (
		SELECT COUNT(*) AS cnt FROM sources s
		JOIN chats c ON c.id = s.chat_id
		WHERE c.enabled = 1 AND c.id != ? GROUP BY s.chat_id
	)`, excludeChatID).Scan(&avg)
	if err != nil {
		return 0, err
	}
	if !avg.Valid {
		return 0, nil
	}
	return avg.Float64, nil
}

// SourceCount 指定频道的已入库来源条数（入库守卫用：拿本频道已入库的视频数
// 跟已启用频道均值比，同口径比较，不再用 Telegram 的消息总数去比来源均值）。
func (d *DB) SourceCount(chatID int64) (int, error) {
	var n int
	err := d.db.QueryRow(`SELECT COUNT(*) FROM sources WHERE chat_id = ?`, chatID).Scan(&n)
	if err != nil {
		return 0, err
	}
	return n, nil
}
