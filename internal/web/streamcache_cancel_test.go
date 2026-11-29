package web

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestStreamCacheCancelWhileQueued 回归测试：排队等全局信号量时
// 客户端断开（ctx 取消），不能把信号量卡死。
//
// 旧实现在「还没拿到信号量就被取消」的分支里也调 releaseSem，
// 而 releaseSem 会从空 channel 里收一个令牌——它收走的是另一个
// 正在播放的请求刚放进来的令牌，那个请求随后归还时就会永远阻塞，
// 信号量被卡住，后续所有播放都一直缓冲。
func TestStreamCacheCancelWhileQueued(t *testing.T) {
	c := newStreamCache(128*1024, 1<<20)
	// 信号量容量是 streamMaxConcurrent（4）：要让一个请求排队，
	// 需先占满 4 个空位。
	keys := make([]chunkKey, 4)
	releases := make([]chan struct{}, 4)
	dones := make([]chan error, 4)
	for i := 0; i < 4; i++ {
		keys[i] = chunkKey{source: 1, doc: 1, index: int64(i)}
		releases[i] = make(chan struct{})
		dones[i] = make(chan error, 1)
		go func(k chunkKey, release chan struct{}, done chan error) {
			_, err := c.fetch(context.Background(), k, func(ctx context.Context) ([]byte, error) {
				<-release
				return []byte("block"), nil
			})
			done <- err
		}(keys[i], releases[i], dones[i])
	}

	// 等 4 路都占住信号量：第 5 个 fetch 必须排队。
	time.Sleep(200 * time.Millisecond)

	k5 := chunkKey{source: 1, doc: 1, index: 4}
	ctx5, cancel5 := context.WithCancel(context.Background())
	done5 := make(chan error, 1)
	go func() {
		_, err := c.fetch(ctx5, k5, func(ctx context.Context) ([]byte, error) {
			return []byte("block5"), nil
		})
		done5 <- err
	}()
	time.Sleep(100 * time.Millisecond)
	cancel5()

	select {
	case err := <-done5:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("排队中的请求取消后应返回 context.Canceled，实际 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("排队中的请求取消后 2 秒内没有返回（可能卡在 releaseSem）")
	}

	// 放行 4 路，信号量必须能正常归还。
	for _, r := range releases {
		close(r)
	}
	for i, d := range dones {
		select {
		case err := <-d:
			if err != nil {
				t.Fatalf("第 %d 路 fetch 应成功，实际 %v", i+1, err)
			}
		case <-time.After(2 * time.Second):
			t.Fatalf("第 %d 路释放后 2 秒内没有完成，信号量可能已被偷走", i+1)
		}
	}

	// 信号量没卡死：新的 fetch 应能立即拿到令牌并完成。
	k6 := chunkKey{source: 1, doc: 1, index: 5}
	done6 := make(chan error, 1)
	go func() {
		_, err := c.fetch(context.Background(), k6, func(ctx context.Context) ([]byte, error) {
			return []byte("block6"), nil
		})
		done6 <- err
	}()
	select {
	case err := <-done6:
		if err != nil {
			t.Fatalf("信号量恢复后 k6 fetch 应成功，实际 %v", err)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("k6 fetch 2 秒内没有完成，信号量被卡死")
	}
}
