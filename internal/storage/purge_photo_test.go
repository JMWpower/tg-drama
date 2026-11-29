package storage

import (
	"path/filepath"
	"testing"
)

// 只有预览图、没有剧集的空壳剧都要清掉，不只清名字是分类词的：
// 海报/季宣图先到时会给每张图建一部剧，实测占库 58%；用户收藏过的除外。
func TestPurgePhotoOnlyShows(t *testing.T) {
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
	mustExec(`INSERT INTO shows (id, name, norm_name, created_at, updated_at) VALUES
		(1, '持械入宋第一季', '持械入宋第一季', 0, 0),
		(2, '诱惑', '诱惑', 0, 0),
		(3, '有集的剧', '有集的剧', 0, 0),
		(4, '收藏的空壳', '收藏的空壳', 0, 0)`)
	mustExec(`INSERT INTO episodes (id, show_id, episode_no, created_at, updated_at)
		VALUES (1, 3, 1, 0, 0)`)
	mustExec(`INSERT INTO show_photos (show_id, chat_id, message_id, doc_id, width, height, created_at) VALUES
		(1, 1, 10, 101, 720, 1280, 0),
		(2, 1, 11, 102, 720, 1280, 0),
		(4, 1, 12, 103, 720, 1280, 0)`)
	mustExec(`INSERT INTO favorites (show_id, created_at, base_ep) VALUES (4, 0, 0)`)

	n, err := d.purgePhotoOnlyShows()
	if err != nil {
		t.Fatalf("purge: %v", err)
	}
	if n != 2 {
		t.Fatalf("应清掉 2 部空壳（持械入宋第一季、诱惑），实际 %d 部", n)
	}
	remaining := 0
	if err := d.db.QueryRow(`SELECT COUNT(*) FROM shows`).Scan(&remaining); err != nil {
		t.Fatalf("count shows: %v", err)
	}
	if remaining != 2 {
		t.Fatalf("应剩下 2 部（有集的剧、收藏的空壳），实际 %d 部", remaining)
	}
	var leftover string
	if err := d.db.QueryRow(`SELECT GROUP_CONCAT(id) FROM shows`).Scan(&leftover); err != nil {
		t.Fatalf("list ids: %v", err)
	}
	if leftover != "3,4" {
		t.Fatalf("剩下的应是 3、4，实际 %s", leftover)
	}
}
