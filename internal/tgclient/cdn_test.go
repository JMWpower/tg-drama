package tgclient

import "testing"

// TestAlignCDNRequest 回归测试：CDN 最后一块 / 块中间残段
// 长度、起点都不对齐时，旧实现直接报「CDN 分片未对齐」，
// 文件播不到尾、续播/拖动到尾部也失败。
func TestAlignCDNRequest(t *testing.T) {
	cases := []struct {
		offset, limit int64
		wantOff       int64
		wantSkip      int
	}{
		// 最后一块：长度任意
		{offset: 1048576, limit: 12345, wantOff: 1048576, wantSkip: 0},
		{offset: 0, limit: 131072, wantOff: 0, wantSkip: 0},
		// 块中间残段：起点任意
		{offset: 500000, limit: 100000, wantOff: 499712, wantSkip: 288},
		{offset: 4097, limit: 100, wantOff: 4096, wantSkip: 1},
		// 只有 1 字节的尾部
		{offset: 2097152, limit: 1, wantOff: 2097152, wantSkip: 0},
	}
	for _, c := range cases {
		off, lim, skip := alignCDNRequest(c.offset, int(c.limit))
		if off != c.wantOff || skip != c.wantSkip {
			t.Fatalf("alignCDNRequest(%d,%d) = (%d,%d,%d)，期望起点 %d skip %d",
				c.offset, c.limit, off, lim, skip, c.wantOff, c.wantSkip)
		}
		if off%cdnMinChunk != 0 || lim%cdnMinChunk != 0 {
			t.Fatalf("alignCDNRequest(%d,%d) 未对齐到 4KB：(%d,%d)", c.offset, c.limit, off, lim)
		}
		if lim%cdnHashWindow != 0 {
			t.Fatalf("alignCDNRequest(%d,%d) 未补到 128KB 哈希窗口：limit=%d", c.offset, c.limit, lim)
		}
		if int64(skip)+c.limit > int64(lim) {
			t.Fatalf("alignCDNRequest(%d,%d) 对齐后长度 %d 装不下请求", c.offset, c.limit, lim)
		}
		// 对齐后的请求必须能拆成合法的 CDN 分片计划。
		if _, err := buildCDNRequestPlan(off, lim); err != nil {
			t.Fatalf("alignCDNRequest(%d,%d) 产出的计划非法：%v", c.offset, c.limit, err)
		}
	}
}

func TestBuildCDNRequestPlanRejectsUnaligned(t *testing.T) {
	if _, err := buildCDNRequestPlan(0, 12345); err == nil {
		t.Fatal("未对齐的 limit 应被拒绝")
	}
	if _, err := buildCDNRequestPlan(100, 4096); err == nil {
		t.Fatal("未对齐的 offset 应被拒绝")
	}
}
