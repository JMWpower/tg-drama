package storage

import (
	"path/filepath"
	"testing"
)

// 合并集：单个视频文案写「第16集，第17集」时只建一集（16），末集号记 17，
// 前端显示「16/17」按钮点播该视频；16/17 中任意一集真的独立存在时，
// 末集号收回到该集之前，不与独立集重叠。
func TestUpsertEpisodeRange(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	showID, _, err := d.UpsertShow("死灵法师 我即是天灾", "死灵法师 我即是天灾")
	if err != nil {
		t.Fatalf("upsert show: %v", err)
	}
	epEnd := func(id int64) int {
		e, err := d.GetEpisode(id)
		if err != nil {
			t.Fatalf("get episode %d: %v", id, err)
		}
		return e.EpisodeEnd
	}

	// 1. 单视频覆盖 16-17：末集号记 17
	ep16, inserted, err := d.UpsertEpisodeRange(showID, 16, 17)
	if err != nil || !inserted {
		t.Fatalf("upsert 16-17: %v inserted=%v", err, inserted)
	}
	if got := epEnd(ep16); got != 17 {
		t.Fatalf("16 集末集号 = %d，期望 17", got)
	}

	// 2. 之后独立的 17 集出现：16 的末集收回 16
	ep17, _, err := d.UpsertEpisodeRange(showID, 17, 17)
	if err != nil {
		t.Fatalf("upsert 17: %v", err)
	}
	if got := epEnd(ep16); got != 16 {
		t.Fatalf("17 集出现后 16 集末集号 = %d，期望 16", got)
	}
	if got := epEnd(ep17); got != 17 {
		t.Fatalf("17 集末集号 = %d，期望 17", got)
	}

	// 3. 反向顺序：先有独立的 17，再来 16-17 的视频：末集封顶到 16
	show2, _, err := d.UpsertShow("另一部剧", "另一部剧")
	if err != nil {
		t.Fatalf("upsert show2: %v", err)
	}
	if _, _, err := d.UpsertEpisodeRange(show2, 17, 17); err != nil {
		t.Fatalf("upsert show2 17: %v", err)
	}
	ep16b, _, err := d.UpsertEpisodeRange(show2, 16, 17)
	if err != nil {
		t.Fatalf("upsert show2 16-17: %v", err)
	}
	if got := epEnd(ep16b); got != 16 {
		t.Fatalf("已有 17 时 16 集末集号 = %d，期望 16", got)
	}

	// 4. 已有集的末集可以拓宽（17 不存在时，5 集从单集拓宽到 5-6）
	show3, _, err := d.UpsertShow("第三部剧", "第三部剧")
	if err != nil {
		t.Fatalf("upsert show3: %v", err)
	}
	ep5, _, err := d.UpsertEpisodeRange(show3, 5, 5)
	if err != nil {
		t.Fatalf("upsert show3 5: %v", err)
	}
	if _, _, err := d.UpsertEpisodeRange(show3, 5, 6); err != nil {
		t.Fatalf("widen show3 5-6: %v", err)
	}
	if got := epEnd(ep5); got != 6 {
		t.Fatalf("拓宽后 5 集末集号 = %d，期望 6", got)
	}
}

// IngestBatch + ListEpisodes + NextEpisode 对合并集的端到端：
// 15、16/17、18 三个按钮，看完 16/17 后下一集是 18。
func TestIngestBatchMergedEpisode(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	chatID, err := d.UpsertChat(&Chat{TgChatID: 7, Name: "动漫短剧", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	mk := func(epNo, epEnd, msgID int) PendingSource {
		return PendingSource{
			ShowName:   "死灵法师 我即是天灾",
			NormName:   "死灵法师 我即是天灾",
			EpisodeNo:  epNo,
			EpisodeEnd: epEnd,
			Source: Source{
				ChatID: chatID, MessageID: msgID,
				FileName: "video.mp4", FileSize: 1 << 20, Mime: "video/mp4",
				DocID: int64(1000 + msgID), AccessHash: 7,
			},
		}
	}
	if _, err := d.IngestBatch(chatID, []PendingSource{
		mk(15, 15, 1),
		mk(16, 17, 2), // 单视频覆盖 16-17
		mk(18, 18, 3),
	}, nil); err != nil {
		t.Fatalf("ingest: %v", err)
	}

	shows, err := d.ListShows("", "", 10, 0)
	if err != nil || len(shows) != 1 {
		t.Fatalf("list shows: %v %d", err, len(shows))
	}
	if shows[0].EpLatest != 18 {
		t.Fatalf("最新集 = %d，期望 18", shows[0].EpLatest)
	}
	eps, err := d.ListEpisodes(shows[0].ID)
	if err != nil {
		t.Fatalf("list episodes: %v", err)
	}
	if len(eps) != 3 {
		t.Fatalf("集数 = %d，期望 3（15、16/17、18）", len(eps))
	}
	if eps[1].EpisodeNo != 16 || eps[1].EpisodeEnd != 17 {
		t.Fatalf("第二集 = %+v，期望 16-17", eps[1])
	}
	next, err := d.NextEpisode(eps[0].ID)
	if err != nil || next.ID != eps[1].ID {
		t.Fatalf("15 的下一集应是 16/17，得到 %+v, %v", next, err)
	}
	next, err = d.NextEpisode(eps[1].ID)
	if err != nil || next.ID != eps[2].ID {
		t.Fatalf("16/17 的下一集应是 18，得到 %+v, %v", next, err)
	}
}
