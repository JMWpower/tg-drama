package tgclient

import (
	"context"
	"testing"

	"github.com/gotd/td/bin"
	"github.com/gotd/td/tg"

	"tgdrama/internal/config"
	"tgdrama/internal/storage"
)

// selfInvoker 假 MTProto Invoker：users.getUsers 返回固定账号 ID。
type selfInvoker struct {
	selfID int64
	calls  int
}

func (f *selfInvoker) Invoke(ctx context.Context, input bin.Encoder, output bin.Decoder) error {
	if _, ok := input.(*tg.UsersGetUsersRequest); ok {
		f.calls++
		if box, ok := output.(*tg.UserClassVector); ok && box != nil {
			box.Elems = []tg.UserClass{&tg.User{ID: f.selfID}}
		}
	}
	return nil
}

// TestSelfID 返回当前账号 ID，且只问一次 Telegram（缓存）。
func TestSelfID(t *testing.T) {
	cfg := config.Default()
	cfg.Data.Dir = t.TempDir()
	if err := cfg.EnsureDirs(); err != nil {
		t.Fatal(err)
	}
	db, err := storage.Open(cfg.Data.Dir + "/test.db")
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	svc, err := New(cfg, db)
	if err != nil {
		t.Fatal(err)
	}
	// 未登录时拿不到
	if _, err := svc.SelfID(context.Background()); err == nil {
		t.Fatal("未登录时 SelfID 应返回错误")
	}
	inv := &selfInvoker{selfID: 777}
	svc.SetAPIForTest(tg.NewClient(inv))
	id, err := svc.SelfID(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if id != 777 {
		t.Fatalf("SelfID = %d，期望 777", id)
	}
	// 第二次直接走缓存，不再问 Telegram
	if _, err := svc.SelfID(context.Background()); err != nil {
		t.Fatal(err)
	}
	if inv.calls != 1 {
		t.Fatalf("users.getUsers 调用了 %d 次，期望 1（缓存）", inv.calls)
	}
	// 退出登录后缓存清掉
	if err := svc.Logout(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := svc.SelfID(context.Background()); err == nil {
		t.Fatal("退出登录后 SelfID 应返回错误")
	}
}
