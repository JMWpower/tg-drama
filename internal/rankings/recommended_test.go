package rankings

import (
	"context"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"tgdrama/internal/storage"
)

func itoa(v int64) string { return strconv.FormatInt(v, 10) }

// 造一个真的可播库：启用频道 → 剧 → 1 集 → 1 条来源。
func mkPlayableShowForReco(t *testing.T, db *storage.DB, chatID int64, name string) int64 {
	t.Helper()
	showID, _, err := db.UpsertShow(name, name)
	if err != nil {
		t.Fatal(err)
	}
	epID, _, err := db.UpsertEpisode(showID, 1)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := db.UpsertSource(&storage.Source{
		EpisodeID: epID, ChatID: chatID, MessageID: int(showID) * 100,
		FileName: "v.mp4", DocID: 5, AccessHash: 6, FileReference: []byte("ref"),
	}); err != nil {
		t.Fatal(err)
	}
	return showID
}

func TestRecommendedAggregatesAllBoards(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	chatID, err := db.UpsertChat(&storage.Chat{TgChatID: 111, Name: "测试频道", Type: "channel", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	jia := mkPlayableShowForReco(t, db, chatID, "甲")
	yi := mkPlayableShowForReco(t, db, chatID, "乙")
	bing := mkPlayableShowForReco(t, db, chatID, "丙")
	ding := mkPlayableShowForReco(t, db, chatID, "丁")

	svc := New(db, dir, 12*time.Hour, 5*time.Second, nil)
	svc.sources = []*source{
		fakeSource("a", func() ([]Item, error) {
			return []Item{
				{Rank: 1, Title: "甲", Cover: "https://cdn.example.com/a.jpg"},
				{Rank: 2, Title: "乙", Cover: "//cdn.example.com/y.jpg"},
				{Rank: 3, Title: "丙"},
			}, nil
		}),
		fakeSource("b", func() ([]Item, error) {
			return []Item{
				{Rank: 1, Title: "乙", Cover: "cover-b.jpg"},
				{Rank: 2, Title: "丁"},
				{Rank: 3, Title: "甲", Cover: "/b.jpg"},
			}, nil
		}),
		fakeSource("c", func() ([]Item, error) {
			return []Item{{Rank: 2, Title: "丙"}}, nil
		}),
	}
	if err := svc.Refresh(context.Background(), false); err != nil {
		t.Fatal(err)
	}

	got := svc.Recommended(100)
	// 最好名次：乙 1、甲 1、丙 2、丁 2；第 1 名的排前面，
	// 同名次按名次和排：乙（1+2=3）在甲（1+3=4）前；
	// 丙上榜 2 个榜，在只上 1 个榜的丁前面。
	want := []int64{yi, jia, bing, ding}
	if len(got) != len(want) {
		t.Fatalf("推荐应有 %d 部，实际 %d: %+v", len(want), len(got), got)
	}
	for i, id := range want {
		if got[i].Show == nil || got[i].Show.ID != id {
			t.Fatalf("第 %d 位应是 show %d，实际 %+v", i, id, got[i])
		}
	}
	// 聚合字段
	if got[0].BestRank != 1 || got[0].Top1 != 1 || got[0].Boards != 2 || got[0].RankSum != 3 {
		t.Fatalf("乙的聚合字段异常: %+v", got[0])
	}
	if got[2].BestRank != 2 || got[2].Top1 != 0 || got[2].Boards != 2 || got[2].RankSum != 5 {
		t.Fatalf("丙的聚合字段异常: %+v", got[2])
	}
	// limit 生效
	if len(svc.Recommended(2)) != 2 {
		t.Fatal("limit=2 应只返回 2 条")
	}
}

func TestBoardCover(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	chatID, err := db.UpsertChat(&storage.Chat{TgChatID: 111, Name: "测试频道", Type: "channel", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	jia := mkPlayableShowForReco(t, db, chatID, "甲")
	yi := mkPlayableShowForReco(t, db, chatID, "乙")
	ding := mkPlayableShowForReco(t, db, chatID, "丁")

	svc := New(db, dir, 12*time.Hour, 5*time.Second, nil)
	svc.sources = []*source{
		fakeSource("a", func() ([]Item, error) {
			return []Item{
				{Rank: 1, Title: "甲", Cover: "https://cdn.example.com/a.jpg"},
				{Rank: 2, Title: "乙", Cover: "//cdn.example.com/y.jpg"},
			}, nil
		}),
		fakeSource("b", func() ([]Item, error) {
			return []Item{
				{Rank: 1, Title: "乙", Cover: "cover-b.jpg"},
				{Rank: 2, Title: "丁"},
				{Rank: 3, Title: "甲", Cover: "/b.jpg"},
			}, nil
		}),
	}
	if err := svc.Refresh(context.Background(), false); err != nil {
		t.Fatal(err)
	}

	// 甲最好名次在 A 榜第 1 名：取 A 榜封面
	if got := svc.BoardCover(jia); got != "https://cdn.example.com/a.jpg" {
		t.Fatalf("甲的榜单封面应是 A 榜地址，实际 %q", got)
	}
	// 乙最好名次在 B 榜第 1 名：取 B 榜的相对地址，按榜单地址补全
	if got := svc.BoardCover(yi); got != "https://example.com/cover-b.jpg" {
		t.Fatalf("乙的榜单封面应补全为绝对地址，实际 %q", got)
	}
	// 丁没有任何榜单封面
	if got := svc.BoardCover(ding); got != "" {
		t.Fatalf("丁不应有榜单封面，实际 %q", got)
	}
	// 不存在的剧
	if got := svc.BoardCover(999999); got != "" {
		t.Fatalf("不存在的剧不应有榜单封面，实际 %q", got)
	}
}

func TestResolveBoardCover(t *testing.T) {
	cases := []struct {
		base, cover, want string
	}{
		{"https://a.com/list", "/x.jpg", "https://a.com/x.jpg"},
		{"https://a.com/list", "x.jpg", "https://a.com/x.jpg"},
		{"https://a.com/list", "//cdn.com/x.jpg", "https://cdn.com/x.jpg"},
		{"https://a.com/list", "https://b.com/y.png", "https://b.com/y.png"},
		{"https://a.com/list", "data:image/png;base64,xxx", ""},
		{"https://a.com/list", "", ""},
		{"", "/x.jpg", ""},
	}
	for _, c := range cases {
		if got := resolveBoardCover(c.base, c.cover); got != c.want {
			t.Fatalf("resolveBoardCover(%q, %q) = %q，期望 %q", c.base, c.cover, got, c.want)
		}
	}
}

func TestDownloadBoardCover(t *testing.T) {
	// 1x1 PNG（67 字节）+ 填充：下载要求 ≥1024 字节，内容嗅探只看前 512 字节
	png := []byte{0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a,
		0x00, 0x00, 0x00, 0x0d, 0x49, 0x48, 0x44, 0x52,
		0x00, 0x00, 0x00, 0x01, 0x00, 0x00, 0x00, 0x01,
		0x08, 0x06, 0x00, 0x00, 0x00, 0x1f, 0x15, 0xc4,
		0x89, 0x00, 0x00, 0x00, 0x0a, 0x49, 0x44, 0x41,
		0x54, 0x78, 0x9c, 0x63, 0x00, 0x01, 0x00, 0x00,
		0x05, 0x00, 0x01, 0x0d, 0x0a, 0x2d, 0xb4, 0x00,
		0x00, 0x00, 0x00, 0x49, 0x45, 0x4e, 0x44, 0xae,
		0x42, 0x60, 0x82}
	body := append(append([]byte{}, png...), []byte(strings.Repeat("x", 2000))...)
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "image/png")
		_, _ = w.Write(body)
	}))
	defer ts.Close()

	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer db.Close()
	chatID, err := db.UpsertChat(&storage.Chat{TgChatID: 111, Name: "测试频道", Type: "channel", Enabled: true})
	if err != nil {
		t.Fatal(err)
	}
	jia := mkPlayableShowForReco(t, db, chatID, "甲")
	yi := mkPlayableShowForReco(t, db, chatID, "乙")

	svc := New(db, dir, 12*time.Hour, 5*time.Second, nil)
	svc.sources = []*source{
		fakeSource("a", func() ([]Item, error) {
			return []Item{{Rank: 1, Title: "甲", Cover: ts.URL + "/cover.png"}}, nil
		}),
	}
	if err := svc.Refresh(context.Background(), false); err != nil {
		t.Fatal(err)
	}
	coverDir := filepath.Join(dir, "covers")
	path, ok := svc.DownloadBoardCover(context.Background(), jia, coverDir)
	if !ok {
		t.Fatal("应下载成功")
	}
	if path != filepath.Join(coverDir, "show-"+itoa(jia)+".jpg") {
		t.Fatalf("落盘路径异常: %q", path)
	}
	raw, err := os.ReadFile(path)
	if err != nil || len(raw) != len(body) || string(raw[:8]) != string(png[:8]) {
		t.Fatalf("落盘文件异常: len=%d err=%v", len(raw), err)
	}
	// 乙没有榜单封面：下载失败
	if _, ok := svc.DownloadBoardCover(context.Background(), yi, coverDir); ok {
		t.Fatal("没有榜单封面的剧不应下载成功")
	}
}
