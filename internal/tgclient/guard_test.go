package tgclient

import (
	"context"
	"path/filepath"
	"strconv"
	"testing"

	"github.com/gotd/td/tg"

	"tgdrama/internal/config"
	"tgdrama/internal/storage"
)

func newGuardTestService(t *testing.T) (*Service, *storage.DB) {
	t.Helper()
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	cfg := config.Default()
	cfg.Data.Dir = dir
	svc, err := New(cfg, db)
	if err != nil {
		t.Fatalf("new service: %v", err)
	}
	return svc, db
}

func guardChat(t *testing.T, db *storage.DB, tgID int64, name string) *storage.Chat {
	t.Helper()
	if _, err := db.UpsertChat(&storage.Chat{TgChatID: tgID, AccessHash: 1, Name: name, Type: "channel", Enabled: true}); err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	c, err := db.GetChatByTgID(tgID)
	if err != nil || c == nil || !c.Enabled {
		t.Fatalf("get chat: %+v %v", c, err)
	}
	return c
}

func unlabeledMsgs(firstEp, n, startMsg int) []*tg.Message {
	msgs := make([]*tg.Message, 0, n)
	for i := 0; i < n; i++ {
		ep := firstEp + i
		msgs = append(msgs, videoMessage(ep, "某剧 第"+strconv.Itoa(ep)+"集", int64(startMsg+i)))
	}
	return msgs
}

// 成人门：两轮 20 条全无成人标签，关闭频道，本页不落盘。
// 注意频道名要用中性的（带成人标记的名字会直接通过，见 TestGuardGateNameFastPass）。
func TestGuardGateClosesAfter20Unlabeled(t *testing.T) {
	svc, db := newGuardTestService(t)
	c := guardChat(t, db, 300, "AI短剧频道")
	if n, err := svc.ingestPage(context.Background(), c, unlabeledMsgs(1, 20, 3000), nil, true); err != nil || n != 0 {
		t.Fatalf("ingest 20 unlabeled = %d, %v, want 0 (gate closed, page dropped)", n, err)
	}
	after, err := db.GetChatByTgID(300)
	if err != nil || after.Enabled {
		t.Fatalf("chat after gate = %+v %v, want disabled", after, err)
	}
	// 20 条都没落盘：库里没有这部剧
	shows, err := db.SearchShows("某剧", 10)
	if err != nil || len(shows) != 0 {
		t.Fatalf("shows after gate close = %d %v, want 0", len(shows), err)
	}
	// 已关闭的频道不再入库（新加载的频道对象也一样拦）
	if n, err := svc.ingestPage(context.Background(), after, []*tg.Message{videoMessage(21, "某剧 第21集 #ai成人短剧", 3021)}, nil, true); err != nil || n != 0 {
		t.Fatalf("ingest after close = %d, %v, want 0", n, err)
	}
}

// 成人门：第一轮 10 条里有一条带标签即通过，之后永不再查。
func TestGuardGatePassesOnLabeled(t *testing.T) {
	svc, db := newGuardTestService(t)
	c := guardChat(t, db, 301, "AI短剧频道")
	ctx := context.Background()
	msgs := unlabeledMsgs(1, 9, 3100)
	msgs = append(msgs, videoMessage(10, "某剧 第10集 #ai成人短剧", 3110))
	if n, err := svc.ingestPage(ctx, c, msgs, nil, true); err != nil || n != 10 {
		t.Fatalf("ingest 9 unlabeled + 1 labeled = %d, %v, want 10", n, err)
	}
	// 通过后又来 10 条无标签也不再查，照常入库
	more := unlabeledMsgs(11, 10, 3110)
	if n, err := svc.ingestPage(ctx, c, more, nil, true); err != nil || n != 10 {
		t.Fatalf("ingest after pass = %d, %v, want 10", n, err)
	}
	after, err := db.GetChatByTgID(301)
	if err != nil || !after.Enabled {
		t.Fatalf("chat after pass = %+v %v, want enabled", after, err)
	}
}

// 成人门第二轮确认：第一轮 10 条全无标签先不关，第二轮里出现带标签的即通过
// （早期帖子标签不全的成人频道就是这个样子，不能在第一轮就误关）。
func TestGuardGateSecondWindowSavesChannel(t *testing.T) {
	svc, db := newGuardTestService(t)
	c := guardChat(t, db, 304, "AI短剧频道")
	ctx := context.Background()
	if n, err := svc.ingestPage(ctx, c, unlabeledMsgs(1, 10, 3400), nil, true); err != nil || n != 10 {
		t.Fatalf("ingest window 1 = %d, %v, want 10 (suspicious, not closed yet)", n, err)
	}
	mid, err := db.GetChatByTgID(304)
	if err != nil || !mid.Enabled {
		t.Fatalf("chat after window 1 = %+v %v, want still enabled", mid, err)
	}
	second := unlabeledMsgs(11, 10, 3410)
	second[2] = videoMessage(13, "某剧 第13集 #ai成人短剧", 3413)
	if n, err := svc.ingestPage(ctx, c, second, nil, true); err != nil || n != 10 {
		t.Fatalf("ingest window 2 = %d, %v, want 10 (labeled in window 2 passes)", n, err)
	}
	after, err := db.GetChatByTgID(304)
	if err != nil || !after.Enabled {
		t.Fatalf("chat after window 2 = %+v %v, want enabled", after, err)
	}
}

// 成人门跨页累计：第 1 页 6 条、第 2 页 4 条（第一轮满 10 条，只记可疑、不关、
// 本页照常存），第 3 页 10 条无标签攒满 20 条才关闭，本页不存。
func TestGuardGateAcrossPages(t *testing.T) {
	svc, db := newGuardTestService(t)
	c := guardChat(t, db, 302, "AI短剧频道")
	ctx := context.Background()
	if n, err := svc.ingestPage(ctx, c, unlabeledMsgs(1, 6, 3200), nil, true); err != nil || n != 6 {
		t.Fatalf("ingest page1 = %d, %v, want 6", n, err)
	}
	page2 := unlabeledMsgs(7, 4, 3206)
	if n, err := svc.ingestPage(ctx, c, page2, nil, true); err != nil || n != 4 {
		t.Fatalf("ingest page2 = %d, %v, want 4 (window 1 full, suspicious only)", n, err)
	}
	mid, err := db.GetChatByTgID(302)
	if err != nil || !mid.Enabled {
		t.Fatalf("chat after window 1 = %+v %v, want still enabled", mid, err)
	}
	page3 := unlabeledMsgs(11, 10, 3210)
	if n, err := svc.ingestPage(ctx, c, page3, nil, true); err != nil || n != 0 {
		t.Fatalf("ingest page3 = %d, %v, want 0 (gate closed at 20)", n, err)
	}
	after, err := db.GetChatByTgID(302)
	if err != nil || after.Enabled {
		t.Fatalf("chat after gate = %+v %v, want disabled", after, err)
	}
	// 前两页的 10 条已存（门还没判定时），第 3 页的 10 条没存：
	// 关闭期间列表不显示该频道内容，重新启用后应看到 10 集（数据保留没删）
	shows, err := db.SearchShows("某剧", 10)
	if err != nil || len(shows) != 0 {
		t.Fatalf("shows while disabled = %d %v, want 0 (hidden)", len(shows), err)
	}
	if err := db.SetChatEnabled(302, true); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	shows, err = db.SearchShows("某剧", 10)
	if err != nil || len(shows) != 1 {
		t.Fatalf("shows after re-enable = %d %v, want 1", len(shows), err)
	}
	eps, err := db.ListEpisodes(shows[0].ID)
	if err != nil || len(eps) != 10 {
		t.Fatalf("episodes = %d %v, want 10", len(eps), err)
	}
}

// 频道名带成人标记时成人门直接通过：10 条全无标签也照常入库。
func TestGuardGateNameFastPass(t *testing.T) {
	svc, db := newGuardTestService(t)
	c := guardChat(t, db, 305, "AI成人短剧 免费看 ")
	if n, err := svc.ingestPage(context.Background(), c, unlabeledMsgs(1, 10, 3500), nil, true); err != nil || n != 10 {
		t.Fatalf("ingest 10 unlabeled (adult name) = %d, %v, want 10", n, err)
	}
	after, err := db.GetChatByTgID(305)
	if err != nil || !after.Enabled {
		t.Fatalf("chat after name pass = %+v %v, want enabled", after, err)
	}
	// 只有品牌词黄果的名字也算
	c2 := guardChat(t, db, 306, "AI短剧|黄果短剧|短剧魔改")
	if n, err := svc.ingestPage(context.Background(), c2, unlabeledMsgs(1, 10, 3600), nil, true); err != nil || n != 10 {
		t.Fatalf("ingest 10 unlabeled (huangguo name) = %d, %v, want 10", n, err)
	}
}

// 人工重新启用后守卫不再按旧证据立刻关：成人门已判定不再重查，消息数检查免检。
func TestGuardResetOnReenable(t *testing.T) {
	svc, db := newGuardTestService(t)
	c := guardChat(t, db, 303, "AI短剧频道")
	if n, err := svc.ingestPage(context.Background(), c, unlabeledMsgs(1, 20, 3300), nil, true); err != nil || n != 0 {
		t.Fatalf("ingest 20 unlabeled = %d, %v, want 0 (gate closed)", n, err)
	}
	svc.ResetGuard(303)
	if !svc.guardCountExempt(303) {
		t.Fatalf("count exempt after reset = false, want true")
	}
	if err := db.SetChatEnabled(303, true); err != nil {
		t.Fatalf("re-enable: %v", err)
	}
	// 重开后用新加载的频道对象入库：成人门已判定，不再重查，照常入库
	fresh, err := db.GetChatByTgID(303)
	if err != nil || fresh == nil || !fresh.Enabled {
		t.Fatalf("reload re-enabled chat: %+v %v", fresh, err)
	}
	if n, err := svc.ingestPage(context.Background(), fresh, []*tg.Message{videoMessage(21, "某剧 第21集", 3321)}, nil, true); err != nil || n != 1 {
		t.Fatalf("ingest after reset = %d, %v, want 1", n, err)
	}
	after, err := db.GetChatByTgID(303)
	if err != nil || !after.Enabled {
		t.Fatalf("chat after reset ingest = %+v %v, want enabled", after, err)
	}
}
