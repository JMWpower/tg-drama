package tgclient

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/gotd/td/tg"

	"tgdrama/internal/config"
	"tgdrama/internal/parser"
	"tgdrama/internal/storage"
)

func photoMsg(id int, caption string) *tg.Message {
	return &tg.Message{
		ID:      id,
		Message: caption,
		Media: &tg.MessageMediaPhoto{Photo: &tg.Photo{
			ID:         int64(1000 + id),
			AccessHash: 1,
			Sizes: []tg.PhotoSizeClass{
				&tg.PhotoSize{Type: "y", W: 800, H: 1200},
			},
		}},
	}
}

// 海报/季宣图先到、视频未到时，图片不能新建空壳剧：直接丢弃这张图；
// 旧行为会给每张图建一部剧，实测占库 58%（3285/5657 部是 0 集空壳）。
func TestIngestPhotoUnknownShowCreatesNoShow(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	chatID, err := db.UpsertChat(&storage.Chat{TgChatID: 7, Name: "动漫短剧", Enabled: true})
	if err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	s := &Service{
		db:     db,
		parser: parser.New(),
		cfg:    &config.Config{Data: config.DataConfig{Dir: dir}},
	}
	chat := &storage.Chat{ID: chatID, TgChatID: 7, Enabled: true}
	if err := s.ingestPhoto(context.Background(), chat, photoMsg(1, "动漫短剧：持械入宋第一季")); err != nil {
		t.Fatalf("ingestPhoto: %v", err)
	}
	shows, err := db.ListShows("", "", 100, 0)
	if err != nil {
		t.Fatalf("list shows: %v", err)
	}
	if len(shows) != 0 {
		t.Fatalf("未知剧名的图片不应建剧，实际建出 %d 部：%v", len(shows), shows[0].Name)
	}
}

// 已入库的剧的图片正常归属到该剧。
func TestIngestPhotoKnownShowAttaches(t *testing.T) {
	dir := t.TempDir()
	db, err := storage.Open(filepath.Join(dir, "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer db.Close()
	showID, _, err := db.UpsertShow("死灵法师 我即是天灾", "死灵法师我即是天灾")
	if err != nil {
		t.Fatalf("seed show: %v", err)
	}
	chatID, err := db.UpsertChat(&storage.Chat{TgChatID: 7, Name: "动漫短剧", Enabled: true})
	if err != nil {
		t.Fatalf("seed chat: %v", err)
	}
	s := &Service{
		db:     db,
		parser: parser.New(),
		cfg:    &config.Config{Data: config.DataConfig{Dir: dir}},
	}
	chat := &storage.Chat{ID: chatID, TgChatID: 7, Enabled: true}
	if err := s.ingestPhoto(context.Background(), chat, photoMsg(2, "动漫短剧：死灵法师！我即是天灾 (2026) 第16集，第17集")); err != nil {
		t.Fatalf("ingestPhoto: %v", err)
	}
	photos, err := db.ListShowPhotos(showID)
	if err != nil {
		t.Fatalf("list photos: %v", err)
	}
	if len(photos) != 1 {
		t.Fatalf("照片应归属到已入库的剧 %d，实际 %d 张", showID, len(photos))
	}
}
