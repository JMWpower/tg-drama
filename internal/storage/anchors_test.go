package storage

import (
	"path/filepath"
	"testing"
)

// 封面回填多试几条来源消息：第一条视频没缩略图时换一条同剧视频再试。
func TestListShowDocAnchors(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("open: %v", err)
	}
	defer d.Close()

	mustExec := func(q string, args ...any) {
		t.Helper()
		if _, err := d.db.Exec(q, args...); err != nil {
			t.Fatalf("exec: %v", err)
		}
	}
	mustExec(`INSERT INTO chats (id, tg_chat_id, name, enabled, created_at) VALUES (1, 101, 'A', 1, 0)`)
	mustExec(`INSERT INTO shows (id, name, norm_name, created_at, updated_at) VALUES (1, '测试剧', '测试剧', 0, 0)`)
	for ep := 1; ep <= 3; ep++ {
		mustExec(`INSERT INTO episodes (id, show_id, episode_no, created_at, updated_at) VALUES (?, 1, ?, 0, 0)`, ep, ep)
		mustExec(`INSERT INTO sources (episode_id, chat_id, message_id, doc_id, file_name, created_at) VALUES (?, 1, ?, 100, 'v.mp4', 0)`, ep, ep*10)
	}

	anchors, err := d.ListShowDocAnchors(1, 2)
	if err != nil {
		t.Fatalf("list anchors: %v", err)
	}
	if len(anchors) != 2 || anchors[0].MessageID != 10 || anchors[1].MessageID != 20 {
		t.Fatalf("应返回前 2 条定位（10、20），实际 %+v", anchors)
	}

	// limit <= 0 默认 3 条
	anchors, err = d.ListShowDocAnchors(1, 0)
	if err != nil || len(anchors) != 3 {
		t.Fatalf("默认应返回 3 条，实际 %d err=%v", len(anchors), err)
	}

	// GetShowDocAnchor 仍返回第一条
	a, ok, err := d.GetShowDocAnchor(1)
	if err != nil || !ok || a.MessageID != 10 {
		t.Fatalf("GetShowDocAnchor 应返回第一条（10），实际 %+v ok=%v err=%v", a, ok, err)
	}

	// 没有来源的剧返回空
	anchors, err = d.ListShowDocAnchors(999, 3)
	if err != nil || len(anchors) != 0 {
		t.Fatalf("无来源的剧应返回空，实际 %+v err=%v", anchors, err)
	}
}
