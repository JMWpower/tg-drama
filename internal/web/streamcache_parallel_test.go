package web

import (
	"context"
	"sync/atomic"
	"testing"
	"time"
)

// TestStreamCacheParallelFetches 并行取块（Nekogram/官方做法）：
// 同一时刻最多 streamMaxConcurrent 个 upload.getFile 在飞。
// 4 个块的 fetch 应同时进入 fn（不等前一个完成），第 5 个才排队。
func TestStreamCacheParallelFetches(t *testing.T) {
	c := newStreamCache(128*1024, 1<<20)
	if streamMaxConcurrent != 4 {
		t.Fatalf("streamMaxConcurrent = %d，期望 4（Nekogram/官方默认）", streamMaxConcurrent)
	}
	var started int64
	release := make(chan struct{})
	done := make(chan error, 5)
	keys := make([]chunkKey, 5)
	for i := 0; i < 5; i++ {
		keys[i] = chunkKey{source: 1, doc: 1, index: int64(i)}
	}
	for i := 0; i < 5; i++ {
		go func(k chunkKey) {
			_, err := c.fetch(context.Background(), k, func(ctx context.Context) ([]byte, error) {
				atomic.AddInt64(&started, 1)
				<-release
				return []byte("block"), nil
			})
			done <- err
		}(keys[i])
	}

	// 4 路应同时进入 fn，第 5 路排队等空位。
	deadline := time.Now().Add(3 * time.Second)
	for {
		if atomic.LoadInt64(&started) >= 4 {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("3 秒内只有 %d 路进入 fn，期望 4 路并行", atomic.LoadInt64(&started))
		}
		time.Sleep(10 * time.Millisecond)
	}
	if n := atomic.LoadInt64(&started); n != 4 {
		t.Fatalf("第 5 路不应在 4 个空位占满前进入 fn，实际已进入 %d 路", n)
	}

	// 放行 4 路：第 5 路随后进入并完成。
	close(release)
	for i := 0; i < 5; i++ {
		select {
		case err := <-done:
			if err != nil {
				t.Fatalf("fetch 应成功，实际 %v", err)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("放行后第 %d 个 fetch 3 秒内没有完成", i+1)
		}
	}
	if n := atomic.LoadInt64(&started); n != 5 {
		t.Fatalf("最终应有 5 路进入 fn，实际 %d", n)
	}
}

// TestStreamCacheParallelSameBlockDedup 并行时同一块仍只发一次请求：
// 5 个并发 fetch 要同一块，只有一个进 fn，其余等同一个结果。
func TestStreamCacheParallelSameBlockDedup(t *testing.T) {
	c := newStreamCache(128*1024, 1<<20)
	k := chunkKey{source: 1, doc: 1, index: 0}
	var started int64
	release := make(chan struct{})
	done := make(chan []byte, 5)
	for i := 0; i < 5; i++ {
		go func() {
			data, err := c.fetch(context.Background(), k, func(ctx context.Context) ([]byte, error) {
				atomic.AddInt64(&started, 1)
				<-release
				return []byte("same"), nil
			})
			if err != nil {
				t.Errorf("fetch 应成功，实际 %v", err)
				done <- nil
				return
			}
			done <- data
		}()
	}
	time.Sleep(200 * time.Millisecond)
	if n := atomic.LoadInt64(&started); n != 1 {
		t.Fatalf("同一块应只进 1 次 fn，实际 %d 次", n)
	}
	close(release)
	for i := 0; i < 5; i++ {
		select {
		case data := <-done:
			if string(data) != "same" {
				t.Fatalf("第 %d 个 fetch 返回 %q，期望 same", i+1, data)
			}
		case <-time.After(3 * time.Second):
			t.Fatalf("第 %d 个 fetch 3 秒内没有完成", i+1)
		}
	}
}
