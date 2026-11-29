package tgclient

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"

	"tgdrama/internal/config"
	"tgdrama/internal/storage"
)

// folderInvoker 假 MTProto Invoker：
//   - messages.getDialogFilters 返回预设的分组；
//   - messages.updateDialogFilter 记录创建/更新的分组。
//
// 注意：生产代码不再调 folders.editPeerFolders（实测它对自定义分组一律
// 报 FOLDER_ID_INVALID，updateDialogFilter 的 IncludePeers 就是指派）。
type folderInvoker struct {
	existing []tg.DialogFilterClass
	updated  *tg.DialogFilter
}

func (f *folderInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	switch in := input.(type) {
	case *tg.MessagesGetDialogFiltersRequest:
		_ = in
		if box, ok := output.(*tg.MessagesDialogFilters); ok && box != nil {
			box.Filters = f.existing
		}
		return nil
	case *tg.MessagesUpdateDialogFilterRequest:
		if df, ok := in.Filter.(*tg.DialogFilter); ok {
			f.updated = df
		}
		if box, ok := output.(*tg.BoolBox); ok && box != nil {
			box.Bool = &tg.BoolTrue{}
		}
		return nil
	}
	return nil
}

func newFolderSvc(t *testing.T) *Service {
	t.Helper()
	cfg := config.Default()
	cfg.Data.Dir = t.TempDir()
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(cfg.Data.Dir + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { db.Close() })
	return newFolderSvcWithDB(t, db)
}

func newFolderSvcWithDB(t *testing.T, db *storage.DB) *Service {
	t.Helper()
	cfg := config.Default()
	cfg.Data.Dir = t.TempDir()
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	svc, err := New(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	return svc
}

func dramaChats() []*storage.Chat {
	return []*storage.Chat{
		{TgChatID: 1001, AccessHash: 11, Name: "短剧频道A", Username: "drama_a"},
		{TgChatID: 1002, AccessHash: 22, Name: "短剧频道B", Username: "drama_b"},
	}
}

// TestOrganizeCreatesFolder 没有「短剧」分组时新建，频道全部指过去。
func TestOrganizeCreatesFolder(t *testing.T) {
	svc := newFolderSvc(t)
	inv := &folderInvoker{}
	svc.SetAPIForTest(tg.NewClient(inv))
	res, err := svc.OrganizeDramaChannels(context.Background(), dramaChats())
	if err != nil {
		t.Fatal(err)
	}
	if res.Folder != "短剧" {
		t.Fatalf("folder = %q，期望 短剧", res.Folder)
	}
	if res.FolderID < 2 {
		t.Fatalf("folder_id = %d，期望 >= 2（1 是系统归档）", res.FolderID)
	}
	if len(res.Organized) != 2 {
		t.Fatalf("organized = %v，期望 2 个", res.Organized)
	}
	if inv.updated == nil {
		t.Fatal("应调用 messages.updateDialogFilter 建分组")
	}
	if inv.updated.Title.Text != "短剧" || len(inv.updated.IncludePeers) != 2 {
		t.Fatalf("新建分组 = %+v，期望标题 短剧、2 个成员", inv.updated)
	}
	if inv.updated.Emoticon == "" {
		t.Fatal("新建分组必须带 Emoticon，否则服务器建成 DialogFilterChatlist 而不是普通分组")
	}
	// updateDialogFilter 的 IncludePeers 就是指派，不再调 folders.editPeerFolders。
}

// TestOrganizeReusesFolder 已有「短剧」分组时复用它，原有成员不被踢出，
// 已在分组里的频道不再重复指派。
func TestOrganizeReusesFolder(t *testing.T) {
	svc := newFolderSvc(t)
	existingPeer := &tg.InputPeerChannel{ChannelID: 999, AccessHash: 99}
	inv := &folderInvoker{existing: []tg.DialogFilterClass{
		&tg.DialogFilter{ID: 3, Title: tg.TextWithEntities{Text: "短剧"}, IncludePeers: []tg.InputPeerClass{existingPeer}},
		&tg.DialogFilter{ID: 2, Title: tg.TextWithEntities{Text: "其他分组"}},
	}}
	svc.SetAPIForTest(tg.NewClient(inv))
	chats := append(dramaChats(), &storage.Chat{TgChatID: 999, AccessHash: 99, Name: "已在分组里的频道"})
	res, err := svc.OrganizeDramaChannels(context.Background(), chats)
	if err != nil {
		t.Fatal(err)
	}
	if res.FolderID != 3 {
		t.Fatalf("folder_id = %d，期望复用已有的 3", res.FolderID)
	}
	if len(res.Already) != 1 {
		t.Fatalf("already = %v，期望 1 个已在分组里", res.Already)
	}
	if len(res.Organized) != 2 {
		t.Fatalf("organized = %v，期望 2 个新进分组", res.Organized)
	}
	if inv.updated == nil {
		t.Fatal("应调用 updateDialogFilter 合并成员")
	}
	if len(inv.updated.IncludePeers) != 3 {
		t.Fatalf("合并后分组应有 3 个成员，得到 %d", len(inv.updated.IncludePeers))
	}
}

// TestOrganizeIgnoresChatlist 已有同名 Chatlist（共享文件夹类型）时不复用它，
// 新分组 ID 也要跳过它占用的 ID（只数 DialogFilter 会撞上 id=2，之后每次
// 整理都建在同一个 ID 上，频道永远进不去）。
func TestOrganizeIgnoresChatlist(t *testing.T) {
	svc := newFolderSvc(t)
	inv := &folderInvoker{existing: []tg.DialogFilterClass{
		&tg.DialogFilterChatlist{ID: 2, Title: tg.TextWithEntities{Text: "短剧"}},
		&tg.DialogFilter{ID: 3, Title: tg.TextWithEntities{Text: "其他分组"}},
	}}
	svc.SetAPIForTest(tg.NewClient(inv))
	res, err := svc.OrganizeDramaChannels(context.Background(), dramaChats())
	if err != nil {
		t.Fatal(err)
	}
	if res.FolderID != 4 {
		t.Fatalf("folder_id = %d，期望 4（跳过 Chatlist 占用的 2 和其他分组的 3）", res.FolderID)
	}
	if len(res.Organized) != 2 {
		t.Fatalf("organized = %v，期望 2 个", res.Organized)
	}
	if inv.updated == nil || inv.updated.ID != 4 || inv.updated.Emoticon == "" {
		t.Fatalf("新建分组 = %+v，期望 ID 4 且带 Emoticon", inv.updated)
	}
}

// TestOrganizeNoHash 缺 access_hash 的频道无法定位，应报错而不调接口。
func TestOrganizeNoHash(t *testing.T) {
	svc := newFolderSvc(t)
	inv := &folderInvoker{}
	svc.SetAPIForTest(tg.NewClient(inv))
	_, err := svc.OrganizeDramaChannels(context.Background(), []*storage.Chat{
		{TgChatID: 1001, Name: "没有 access_hash 的频道"},
	})
	if err == nil {
		t.Fatal("缺少 access_hash 时应返回错误")
	}
	if inv.updated != nil {
		t.Fatal("报错前不应调用 updateDialogFilter")
	}
}
