package storage

import (
	"path/filepath"
	"testing"
)

func TestGuardStats(t *testing.T) {
	dir := t.TempDir()
	db, err := Open(filepath.Join(dir, "t.db"))
	if err != nil {
		t.Fatalf("open db: %v", err)
	}
	defer db.Close()

	// 空库：均值 0（没有基线，调用方跳过消息数检查）
	avg, err := db.AverageSourcesPerEnabledChat(0)
	if err != nil || avg != 0 {
		t.Fatalf("empty avg = %v %v, want 0", avg, err)
	}

	adultID, err := db.UpsertChat(&Chat{TgChatID: 1, AccessHash: 1, Name: "AI成人短剧", Type: "channel", Enabled: true})
	if err != nil {
		t.Fatalf("upsert adult chat: %v", err)
	}
	animeID, err := db.UpsertChat(&Chat{TgChatID: 2, AccessHash: 1, Name: "动漫短剧", Type: "channel", Enabled: true})
	if err != nil {
		t.Fatalf("upsert anime chat: %v", err)
	}
	// 成人频道 4 条，动漫频道 2 条
	for i := 0; i < 4; i++ {
		if _, err := db.IngestBatch(adultID, []PendingSource{{
			ShowName: "某剧", NormName: "某剧", EpisodeNo: i + 1,
			Source: Source{ChatID: adultID, MessageID: 100 + i, FileName: "1.mp4"},
			Raw:    RawRecord{Text: "某剧 第1集 #ai成人短剧"},
		}}, nil); err != nil {
			t.Fatalf("ingest adult: %v", err)
		}
	}
	for i := 0; i < 2; i++ {
		if _, err := db.IngestBatch(animeID, []PendingSource{{
			ShowName: "小龙女", NormName: "小龙女", EpisodeNo: i + 1,
			Source: Source{ChatID: animeID, MessageID: 200 + i, FileName: "1.mp4"},
			Raw:    RawRecord{Text: "小龙女 第1集 #AI短剧"},
		}}, nil); err != nil {
			t.Fatalf("ingest anime: %v", err)
		}
	}

	// 均值不含被查的频道本身：查成人频道时只剩动漫频道 2 条，查动漫频道时只剩成人频道 4 条；
	// 两个都算时均值 3；只剩自己时没有基线，返回 0。
	avg, err = db.AverageSourcesPerEnabledChat(adultID)
	if err != nil || avg != 2 {
		t.Fatalf("avg excluding adult = %v %v, want 2", avg, err)
	}
	avg, err = db.AverageSourcesPerEnabledChat(animeID)
	if err != nil || avg != 4 {
		t.Fatalf("avg excluding anime = %v %v, want 4", avg, err)
	}
	avg, err = db.AverageSourcesPerEnabledChat(999)
	if err != nil || avg != 3 {
		t.Fatalf("avg excluding none = %v %v, want 3", avg, err)
	}
}
