package tgclient

import (
	"path/filepath"
	"testing"

	"tgdrama/internal/storage"
)

// 账号里已经退出的频道不能继续留在库里，否则面板一直显示「已启用」；
// 拉不到对话列表时（错误）不调用这个函数，所以这里只测「确认退出」的路径。
func TestPruneMissingChatsDropsDepartedChats(t *testing.T) {
	db, err := storage.Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	for _, c := range []*storage.Chat{
		{TgChatID: 101, Name: "还在的频道", Enabled: true},
		{TgChatID: 102, Name: "已退出的频道", Enabled: true},
	} {
		if _, err := db.UpsertChat(c); err != nil {
			t.Fatalf("seed chat: %v", err)
		}
	}

	s := &Service{db: db}
	s.pruneMissingChats(map[int64]bool{101: true})

	chats, err := db.ListChats()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(chats) != 1 || chats[0].TgChatID != 101 {
		t.Fatalf("应只留下还在的频道，实际 %+v", chats)
	}
}

// 守卫关掉的频道数据要保留、重开即恢复：prune 不能在启动时把已停用频道
// 的数据清掉——它分不清守卫关的（应保留）和人工关的（停用时已就地清掉，
// 这里再清一次只会毁掉守卫关掉的频道的数据）。实测：守卫关 9 个频道后，
// 下次启动 prune 把其中一个的 5262 条来源清掉了，重开后一直是空的。
func TestPruneMissingChatsKeepsDisabledChatsData(t *testing.T) {
	dbPath := filepath.Join(t.TempDir(), "test.db")
	db, err := storage.Open(dbPath)
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	ids := map[int64]int64{}
	for _, c := range []*storage.Chat{
		{TgChatID: 201, Name: "守卫关掉的频道", Enabled: false},
		{TgChatID: 202, Name: "人工停用的频道", Enabled: false},
	} {
		id, err := db.UpsertChat(c)
		if err != nil {
			t.Fatalf("seed chat: %v", err)
		}
		ids[c.TgChatID] = id
	}
	seedSources(t, dbPath, ids[201], 50)
	seedSources(t, dbPath, ids[202], 50)

	s := &Service{db: db}
	// 两个频道都在对话列表里（seen），prune 不应动它们的数据。
	s.pruneMissingChats(map[int64]bool{201: true, 202: true})

	chats, err := db.ListChats()
	if err != nil {
		t.Fatalf("list: %v", err)
	}
	if len(chats) != 2 {
		t.Fatalf("应留下 2 个频道，实际 %+v", chats)
	}
	for tgID, id := range ids {
		n, err := db.SourceCount(id)
		if err != nil {
			t.Fatalf("count: %v", err)
		}
		if n != 50 {
			t.Fatalf("频道 %d 的来源剩 %d 条，期望 50 条（prune 不应清停用频道的数据）", tgID, n)
		}
	}
}
