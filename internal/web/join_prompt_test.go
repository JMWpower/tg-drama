package web

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"

	"tgdrama/internal/storage"
)

// joinPromptInvoker 假 MTProto Invoker：
//   - users.getUsers 返回固定账号 ID（InputUserSelf）；
//   - channels.getChannels 按 joined 映射返回各频道的 Left 标志；
//     failGetChannels 时返回错误，模拟启动负载大导致查询超时（JoinedChannels
//     返回 nil）。
type joinPromptInvoker struct {
	selfID          int64
	joined          map[int64]bool // tgChatID -> 是否已加入（Left = !joined）
	failGetChannels bool
}

func (f *joinPromptInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	switch in := input.(type) {
	case *tg.UsersGetUsersRequest:
		_ = in
		if box, ok := output.(*tg.UserClassVector); ok && box != nil {
			box.Elems = []tg.UserClass{&tg.User{ID: f.selfID}}
		}
		return nil
	case *tg.ChannelsGetChannelsRequest:
		if f.failGetChannels {
			return errors.New("channels.getChannels 超时")
		}
		var chats []tg.ChatClass
		for _, id := range in.ID {
			ch, ok := id.(*tg.InputChannel)
			if !ok {
				continue
			}
			joined := f.joined[ch.ChannelID]
			chats = append(chats, &tg.Channel{ID: ch.ChannelID, Left: !joined})
		}
		if box, ok := output.(*tg.MessagesChatsBox); ok && box != nil {
			box.Chats = &tg.MessagesChats{Chats: chats}
		}
		return nil
	}
	return nil
}

// TestJoinPromptNotAuthorized 未登录时不弹提醒。
func TestJoinPromptNotAuthorized(t *testing.T) {
	h, _ := newTestServer(t)
	code, out := doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("join-prompt 返回 %d %v", code, out)
	}
	if out["show"] != false {
		t.Fatalf("未登录时 show 应为 false: %v", out)
	}
}

// TestRecommendChannelsDynamic 推荐清单：库里已启用的频道在前，兜底的 3 个补在后面。
func TestRecommendChannelsDynamic(t *testing.T) {
	h, store := newTestServer(t)

	// 库里加 2 个已启用频道（带用户名）+ 1 个无用户名的 + 1 个停用的。
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1001, Name: "短剧频道A", Username: "drama_a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1002, Name: "短剧频道B", Username: "drama_b", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1003, Name: "私有频道", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1004, Name: "停用频道", Username: "drama_off", Enabled: false}); err != nil {
		t.Fatal(err)
	}
	// 库里一个与兜底重复的频道：应只出现一次。
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 4425471457, Name: "小黄鸭", Username: "aiduanju_huang_666_888", Enabled: true}); err != nil {
		t.Fatal(err)
	}

	code, out := doJSON(t, h, http.MethodGet, "/api/chats/recommend", nil)
	if code != http.StatusOK {
		t.Fatalf("推荐接口返回 %d %v", code, out)
	}
	list, _ := out["list"].([]any)
	// 库里 3 个带用户名（1001、1002、4425471457）+ 兜底其余 2 个 = 5
	if len(list) != 5 {
		t.Fatalf("推荐频道数 = %d，期望 5: %v", len(list), list)
	}
	first := list[0].(map[string]any)
	if first["username"] != "drama_a" {
		t.Fatalf("库里的频道应在前，第一个 = %v", first)
	}
	for _, item := range list {
		m := item.(map[string]any)
		if m["username"] == "drama_off" || m["tg_chat_id"] == float64(1003) || m["tg_chat_id"] == float64(1004) {
			t.Fatalf("无用户名/停用的频道不应列入推荐: %v", m)
		}
	}
	seen := map[float64]int{}
	for _, item := range list {
		m := item.(map[string]any)
		seen[m["tg_chat_id"].(float64)]++
	}
	if seen[4425471457] != 1 {
		t.Fatalf("与兜底重复的频道应只出现一次: %v", seen)
	}
}

// TestJoinPromptNewAccount 新账号首次登录：库里有频道但账号没加入 → 弹出提醒。
func TestJoinPromptNewAccount(t *testing.T) {
	srv, store := newTestServerRaw(t)
	h := srv.Handler()
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1001, Name: "短剧频道A", Username: "drama_a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1002, Name: "短剧频道B", Username: "drama_b", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// 假账号 777：两个频道都没加入
	srv.svc.SetAPIForTest(tg.NewClient(&joinPromptInvoker{selfID: 777, joined: map[int64]bool{}}))

	code, out := doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("join-prompt 返回 %d %v", code, out)
	}
	if out["show"] != true {
		t.Fatalf("新账号应弹出提醒: %v", out)
	}
	if out["reason"] != "new_account" {
		t.Fatalf("reason = %v，期望 new_account", out["reason"])
	}
	list, _ := out["channels"].([]any)
	if len(list) != 5 {
		// 库里 2 个 + 兜底 3 个
		t.Fatalf("待加入频道数 = %d，期望 5: %v", len(list), list)
	}
}

// TestJoinPromptAlreadyJoined 账号已加入全部推荐频道 → 不弹。
func TestJoinPromptAlreadyJoined(t *testing.T) {
	srv, store := newTestServerRaw(t)
	h := srv.Handler()
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1001, Name: "短剧频道A", Username: "drama_a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	// 兜底的 3 个频道也要先入库，否则 JoinedChannels 拿不到 access_hash
	// 查不到它们的实时状态，只能按「没加入」处理——真实场景里它们在库里，
	// 因为账号加入后会入库。
	for _, c := range defaultRecommendChannels {
		if _, err := store.UpsertChat(&storage.Chat{TgChatID: c.TgChatID, Name: c.Name, Username: c.Username, Enabled: true}); err != nil {
			t.Fatal(err)
		}
	}
	// 假账号 777：已加入库里频道和兜底的 3 个
	srv.svc.SetAPIForTest(tg.NewClient(&joinPromptInvoker{selfID: 777, joined: map[int64]bool{
		1001:       true,
		4425471457: true,
		3894893955: true,
		4341680939: true,
	}}))

	code, out := doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("join-prompt 返回 %d %v", code, out)
	}
	if out["show"] != false {
		t.Fatalf("已加入全部频道时不应弹出: %v", out)
	}
}

// TestJoinPromptCancelThenNoContent 取消不加入后：
// 下次启动库里还是没内容 → 再弹（reason=no_content）；
// 库里有了内容 → 不再弹。
func TestJoinPromptCancelThenNoContent(t *testing.T) {
	srv, store := newTestServerRaw(t)
	h := srv.Handler()
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1001, Name: "短剧频道A", Username: "drama_a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	srv.svc.SetAPIForTest(tg.NewClient(&joinPromptInvoker{selfID: 777, joined: map[int64]bool{}}))

	// 第一次：新账号，弹
	code, out := doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK || out["show"] != true {
		t.Fatalf("第一次应弹出: %d %v", code, out)
	}
	// 第二次（模拟下次启动，账号已记进 KV，不再是新账号）：库里没内容 → 再弹
	code, out = doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("第二次返回 %d %v", code, out)
	}
	if out["show"] != true || out["reason"] != "no_content" {
		t.Fatalf("没内容时下次启动应再弹（no_content）: %v", out)
	}
	// 库里有了内容 → 不再弹
	showID, _, _ := seedShow(t, store)
	_ = showID
	code, out = doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("第三次返回 %d %v", code, out)
	}
	if out["show"] != false {
		t.Fatalf("有了内容后不应再弹: %v", out)
	}
}

// TestJoinPromptCheckFailedWithContent 实时加入状态查不到（启动负载大超时），
// 库里又有内容：老账号不应被误判成新账号弹加入提醒（实测：正式服务首次调用
// join-prompt 时查询超时，KV 里又没记过账号，对着已加入的 12 个频道弹了提醒）。
func TestJoinPromptCheckFailedWithContent(t *testing.T) {
	srv, store := newTestServerRaw(t)
	h := srv.Handler()
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1001, Name: "短剧频道A", Username: "drama_a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1002, Name: "短剧频道B", Username: "drama_b", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	seedShow(t, store) // 库里有内容：这不是空库的新账号
	srv.svc.SetAPIForTest(tg.NewClient(&joinPromptInvoker{selfID: 777, joined: map[int64]bool{}, failGetChannels: true}))

	code, out := doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("join-prompt 返回 %d %v", code, out)
	}
	if out["show"] != false {
		t.Fatalf("查不到加入状态且库里有内容时不应弹出: %v", out)
	}
}

// TestJoinPromptCheckFailedEmptyLibrary 同上但库里没内容：真正的新账号，
// 查不到状态也应弹出提醒（否则新账号永远看不到加入引导）。
func TestJoinPromptCheckFailedEmptyLibrary(t *testing.T) {
	srv, store := newTestServerRaw(t)
	h := srv.Handler()
	if _, err := store.UpsertChat(&storage.Chat{TgChatID: 1001, Name: "短剧频道A", Username: "drama_a", Enabled: true}); err != nil {
		t.Fatal(err)
	}
	srv.svc.SetAPIForTest(tg.NewClient(&joinPromptInvoker{selfID: 777, joined: map[int64]bool{}, failGetChannels: true}))

	code, out := doJSON(t, h, http.MethodGet, "/api/chats/join-prompt", nil)
	if code != http.StatusOK {
		t.Fatalf("join-prompt 返回 %d %v", code, out)
	}
	if out["show"] != true || out["reason"] != "new_account" {
		t.Fatalf("空库新账号查不到状态时应弹出（new_account）: %v", out)
	}
}
