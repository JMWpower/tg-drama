package tgclient

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"
	_ "modernc.org/sqlite"

	"tgdrama/internal/storage"
)

// historyInvoker 假 MTProto Invoker：getHistory 固定返回一页 Count 很大、
// 全是视频的消息。scanHistory 只读不入库，所以消息内容可以极简。
type historyInvoker struct {
	count  int // 频道消息总数（Telegram 侧）
	videos int // 本页视频条数
}

func (h *historyInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	switch in := input.(type) {
	case *tg.MessagesGetHistoryRequest:
		_ = in
		msgs := make([]tg.MessageClass, 0, h.videos)
		for i := 0; i < h.videos; i++ {
			msgs = append(msgs, &tg.Message{
				ID: 100000 - i,
				Media: &tg.MessageMediaDocument{
					Video:    true,
					Document: &tg.Document{ID: int64(5000 + i)},
				},
			})
		}
		if box, ok := output.(*tg.MessagesMessagesBox); ok && box != nil {
			box.Messages = &tg.MessagesChannelMessages{Count: h.count, Messages: msgs}
		}
		return nil
	}
	return nil
}

// seedSources 往指定频道直接插 n 条来源（走原始 SQL，快；只为撑起均值/自查计数）。
func seedSources(t *testing.T, dbPath string, chatPK int64, n int) {
	t.Helper()
	raw, err := sql.Open("sqlite", dbPath)
	if err != nil {
		t.Fatalf("open raw db: %v", err)
	}
	defer raw.Close()
	tx, err := raw.Begin()
	if err != nil {
		t.Fatalf("begin: %v", err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO shows (id, name, norm_name, created_at, updated_at) VALUES (1, '剧', '剧', 0, 0) ON CONFLICT(id) DO NOTHING`); err != nil {
		t.Fatalf("seed show: %v", err)
	}
	if _, err := tx.Exec(`INSERT INTO episodes (id, show_id, episode_no, created_at, updated_at) VALUES (1, 1, 1, 0, 0) ON CONFLICT(id) DO NOTHING`); err != nil {
		t.Fatalf("seed episode: %v", err)
	}
	stmt, err := tx.Prepare(`INSERT INTO sources (episode_id, chat_id, message_id, created_at) VALUES (1, ?, ?, 0)`)
	if err != nil {
		t.Fatalf("prepare: %v", err)
	}
	defer stmt.Close()
	for i := 0; i < n; i++ {
		if _, err := stmt.Exec(chatPK, 1000000+i); err != nil {
			t.Fatalf("seed source %d: %v", i, err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatalf("commit: %v", err)
	}
}

func newCountGuardSvc(t *testing.T) (*Service, *storage.DB, string) {
	t.Helper()
	dir := t.TempDir()
	dbPath := filepath.Join(dir, "test.db")
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	svc := newFolderSvcWithDB(t, db)
	return svc, db, dbPath
}

// TestScanHistoryCountGuardNoFalsePositive 数量门不误关正常频道：
// 被查频道消息总数 17000 条（Telegram 侧 Count），但已入库来源只有 100 条，
// 其他启用频道均值 3000 条——旧做法拿 17000 比 3000+1000 会误关；
// 新做法同口径比（来源数 100 比均值 3000），不应关闭。
func TestScanHistoryCountGuardNoFalsePositive(t *testing.T) {
	svc, db, dbPath := newCountGuardSvc(t)
	ids := map[int64]int64{}
	for _, tgID := range []int64{401, 402, 403} {
		id, err := db.UpsertChat(&storage.Chat{TgChatID: tgID, AccessHash: 1, Name: fmt.Sprintf("频道%d", tgID), Type: "channel", Enabled: true})
		if err != nil {
			t.Fatalf("upsert chat %d: %v", tgID, err)
		}
		ids[tgID] = id
	}
	seedSources(t, dbPath, ids[401], 100)
	seedSources(t, dbPath, ids[402], 3000)
	seedSources(t, dbPath, ids[403], 3000)

	svc.SetAPIForTest(tg.NewClient(&historyInvoker{count: 17000, videos: 10}))
	c, err := db.GetChatByTgID(401)
	if err != nil {
		t.Fatalf("get chat: %v", err)
	}
	msgs, _ := svc.scanHistory(context.Background(), svc.API(), c)
	if len(msgs) != 10 {
		t.Fatalf("scanHistory 返回 %d 条，期望 10 条（不应被数量门拦下）", len(msgs))
	}
	after, err := db.GetChatByTgID(401)
	if err != nil || !after.Enabled {
		t.Fatalf("频道被误关了：%+v %v（Count 17000 但来源只有 100 条）", after, err)
	}
}

// TestScanHistoryCountGuardClosesOutlier 数量门仍能关掉真正的异常大频道：
// 被查频道已入库 12000 条，是均值 3000 条的 4 倍（>3 倍），首屏检查即关闭。
func TestScanHistoryCountGuardClosesOutlier(t *testing.T) {
	svc, db, dbPath := newCountGuardSvc(t)
	ids := map[int64]int64{}
	for _, tgID := range []int64{411, 412, 413} {
		id, err := db.UpsertChat(&storage.Chat{TgChatID: tgID, AccessHash: 1, Name: fmt.Sprintf("频道%d", tgID), Type: "channel", Enabled: true})
		if err != nil {
			t.Fatalf("upsert chat %d: %v", tgID, err)
		}
		ids[tgID] = id
	}
	seedSources(t, dbPath, ids[411], 12000)
	seedSources(t, dbPath, ids[412], 3000)
	seedSources(t, dbPath, ids[413], 3000)

	svc.SetAPIForTest(tg.NewClient(&historyInvoker{count: 17000, videos: 10}))
	c, err := db.GetChatByTgID(411)
	if err != nil {
		t.Fatalf("get chat: %v", err)
	}
	msgs, _ := svc.scanHistory(context.Background(), svc.API(), c)
	if len(msgs) != 0 {
		t.Fatalf("scanHistory 返回 %d 条，期望 0 条（异常大频道应首屏关闭）", len(msgs))
	}
	after, err := db.GetChatByTgID(411)
	if err != nil || after.Enabled {
		t.Fatalf("异常大频道没关掉：%+v %v", after, err)
	}
}

// TestScanHistoryCountGuardBackstop 新频道（库里 0 条）回填时靠视频计数兜底：
// 一页读到 10000 条视频，是均值 3000 条的 3 倍多，应关闭；
// 而只数全部消息的旧做法会在文字/图片多的频道上误触发。
func TestScanHistoryCountGuardBackstop(t *testing.T) {
	svc, db, dbPath := newCountGuardSvc(t)
	ids := map[int64]int64{}
	for _, tgID := range []int64{421, 422, 423} {
		id, err := db.UpsertChat(&storage.Chat{TgChatID: tgID, AccessHash: 1, Name: fmt.Sprintf("频道%d", tgID), Type: "channel", Enabled: true})
		if err != nil {
			t.Fatalf("upsert chat %d: %v", tgID, err)
		}
		ids[tgID] = id
	}
	seedSources(t, dbPath, ids[422], 3000)
	seedSources(t, dbPath, ids[423], 3000)

	svc.SetAPIForTest(tg.NewClient(&historyInvoker{count: 20000, videos: 10000}))
	c, err := db.GetChatByTgID(421)
	if err != nil {
		t.Fatalf("get chat: %v", err)
	}
	msgs, _ := svc.scanHistory(context.Background(), svc.API(), c)
	if len(msgs) != 0 {
		t.Fatalf("scanHistory 返回 %d 条，期望 0 条（视频兜底应关闭）", len(msgs))
	}
	after, err := db.GetChatByTgID(421)
	if err != nil || after.Enabled {
		t.Fatalf("异常大频道没关掉：%+v %v", after, err)
	}
}
