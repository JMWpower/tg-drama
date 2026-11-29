package storage

import (
	"path/filepath"
	"strconv"
	"testing"
)

// TestFinishShowsChunked 大结果集的标签填充必须和单次 IN 查询结果一致，
// 且不能触发大 IN 列表的慢查询（见 finishShowsBatchSize 的注释）。
// 用 500 部带标签的剧覆盖多批边界（200/批）。
// 直接走 showSelectSQL + playableShowWhere + collectShows，
// 和列表/搜索/收藏是同一条标签填充路径（ListShows 还多一道
// singleNoCoverCond，会把只有 1 集又没封面的测试剧藏起来）。
func TestFinishShowsChunked(t *testing.T) {
	d, err := Open(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	for i := 0; i < 500; i++ {
		seedNamedShow(t, d, "测试剧"+strconv.Itoa(i), []string{"标签A", "标签B"})
	}
	rows, err := d.db.Query(showSelectSQL + playableShowWhere + ` ORDER BY s.updated_at DESC`)
	if err != nil {
		t.Fatal(err)
	}
	shows, err := d.collectShows(rows)
	if err != nil {
		t.Fatal(err)
	}
	if len(shows) != 500 {
		t.Fatalf("列表 = %d 部，期望 500", len(shows))
	}
	for _, s := range shows {
		if len(s.Tags) != 2 || s.Tags[0] != "标签A" || s.Tags[1] != "标签B" {
			t.Fatalf("剧 %d 的标签 = %v，期望 [标签A 标签B]", s.ID, s.Tags)
		}
	}
}
