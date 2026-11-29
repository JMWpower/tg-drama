package storage

import (
	"path/filepath"
	"testing"

	"tgdrama/internal/parser"
)

// 带变体的垃圾来源在重建时被删掉：source_variants.source_id 没有
// ON DELETE CASCADE，直接删来源会触发外键约束失败，整个重建回滚
// （v47 在真实库上就这么失败过：2 条垃圾来源里有 1 条带变体）。
func TestRebuildDropsJunkSourceWithVariants(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.db.Exec(q, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	chatID, err := d.UpsertChat(&Chat{TgChatID: 7, Name: "动漫短剧", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	mustExec(`INSERT INTO shows (id, name, norm_name, created_at, updated_at) VALUES (1, '好剧', '好剧', 0, 0)`)
	mustExec(`INSERT INTO episodes (id, show_id, episode_no, episode_end, created_at, updated_at) VALUES (1, 1, 1, 1, 0, 0)`)
	// 一条正常来源 + 一条垃圾来源（随机串文案 + 采集站文件名）
	mustExec(`INSERT INTO sources (id, episode_id, chat_id, message_id, grouped_id, segment_index, file_name, file_size, mime, doc_id, access_hash, caption, download_status, created_at)
		VALUES (1, 1, ?, 10, 0, 0, '好剧.mp4', 100, 'video/mp4', 101, 1, '《好剧》第1集', 'pending', 0)`, chatID)
	mustExec(`INSERT INTO sources (id, episode_id, chat_id, message_id, grouped_id, segment_index, file_name, file_size, mime, doc_id, access_hash, caption, download_status, created_at)
		VALUES (2, 1, ?, 11, 0, 0, 'faststart_oybfvg54.mp4', 100, 'video/mp4', 102, 1, 'Qhwfres4nq btc8', 'pending', 0)`, chatID)
	mustExec(`INSERT INTO source_variants (source_id, doc_id, access_hash, file_size, mime, created_at) VALUES (2, 999, 1, 100, 'video/mp4', 0)`)

	if err := d.RebuildFromRaw(parser.New()); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	var n int
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM sources WHERE id = 2`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("垃圾来源应被删掉，实际剩余 %d，err=%v", n, err)
	}
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM source_variants WHERE source_id = 2`).Scan(&n); err != nil || n != 0 {
		t.Fatalf("垃圾来源的变体应一并删掉，实际剩余 %d，err=%v", n, err)
	}
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM sources WHERE id = 1`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("正常来源应保留，实际 %d，err=%v", n, err)
	}
}

// 同一集有多个来源时，合并集末集取最大值：一个视频只写「第16集」
// （末集 16），另一个写「第16集，第17集」（末集 17），重建后这集
// 应是 16/17，而不是被只写单集的来源盖回 16。
func TestRebuildMergedEpisodeTakesMaxEnd(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.db.Exec(q, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	chatID, err := d.UpsertChat(&Chat{TgChatID: 7, Name: "动漫短剧", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	mustExec(`INSERT INTO shows (id, name, norm_name, created_at, updated_at) VALUES (1, '死灵法师 我即是天灾', '死灵法师我即是天灾', 0, 0)`)
	mustExec(`INSERT INTO episodes (id, show_id, episode_no, episode_end, created_at, updated_at) VALUES (1, 1, 16, 16, 0, 0)`)
	mustExec(`INSERT INTO sources (id, episode_id, chat_id, message_id, grouped_id, segment_index, file_name, file_size, mime, doc_id, access_hash, caption, download_status, created_at)
		VALUES (1, 1, ?, 10, 0, 0, 'a.mp4', 100, 'video/mp4', 101, 1, '《死灵法师 我即是天灾》第16集', 'pending', 0)`, chatID)
	mustExec(`INSERT INTO sources (id, episode_id, chat_id, message_id, grouped_id, segment_index, file_name, file_size, mime, doc_id, access_hash, caption, download_status, created_at)
		VALUES (2, 1, ?, 11, 0, 0, 'b.mp4', 100, 'video/mp4', 102, 1, '《死灵法师 我即是天灾》第16集，第17集', 'pending', 0)`, chatID)

	if err := d.RebuildFromRaw(parser.New()); err != nil {
		t.Fatalf("rebuild: %v", err)
	}
	eps, err := d.ListEpisodes(1)
	if err != nil {
		t.Fatalf("list episodes: %v", err)
	}
	if len(eps) != 1 {
		t.Fatalf("集数 = %d，期望 1", len(eps))
	}
	if eps[0].EpisodeNo != 16 || eps[0].EpisodeEnd != 17 {
		t.Fatalf("集 = %+v，期望 16-17", eps[0])
	}
}
