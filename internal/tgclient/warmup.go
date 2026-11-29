package tgclient

import (
	"context"
	"log"
	"time"
)

// cdnWarmupDCs 登录后预热的 CDN DC 编号：Telegram 共有 5 个 DC，
// 文件重定向里的 DCID 就取自这 5 个，全部预热后任意文件的首播
// 都不用现建 CDN 连接。
var cdnWarmupDCs = []int{1, 2, 3, 4, 5}

// cdnWarmupPoolSize 预热建的连接池大小：与播放取块用的大小一致，
// 这样首播时 s.client.CDN 直接命中缓存，不会再建一个池子。
const cdnWarmupPoolSize = 2

// cdnWarmupInterval 相邻两个 DC 建连的间隔：顺序建、拉开间隔，
// 避免短时间内密集建连触发 Telegram 限流。
const cdnWarmupInterval = 2 * time.Second

// cdnWarmupTimeout 单个 DC 建连的超时：某个 DC 不可达时不拖住整个预热。
const cdnWarmupTimeout = 10 * time.Second

// warmupCDNDCs 顺序预热一批 CDN DC 的连接池。dial 负责建连，
// 返回 nil 表示该 DC 已建好（或已在缓存里）。
// 任意一个 DC 失败只记日志，继续下一个；ctx 取消时立即停止。
func warmupCDNDCs(ctx context.Context, dial func(context.Context, int) error, dcs []int, interval time.Duration) {
	for i, dcID := range dcs {
		if ctx.Err() != nil {
			return
		}
		dialCtx, cancel := context.WithTimeout(ctx, cdnWarmupTimeout)
		err := dial(dialCtx, dcID)
		cancel()
		if err != nil {
			log.Printf("预热 CDN DC %d 失败: %v", dcID, err)
		} else {
			log.Printf("CDN DC %d 已预热", dcID)
		}
		if i < len(dcs)-1 {
			select {
			case <-ctx.Done():
				return
			case <-time.After(interval):
			}
		}
	}
}

// warmupCDNs 登录后后台预热 CDN DC 连接池。只在 client 已创建时跑，
// 失败不影响登录与播放（播放时仍会按需建连，只是首播要多等一次握手）。
func (s *Service) warmupCDNs(ctx context.Context) {
	if s == nil || s.client == nil {
		return
	}
	warmupCDNDCs(ctx, func(dialCtx context.Context, dcID int) error {
		_, err := s.client.CDN(dialCtx, dcID, cdnWarmupPoolSize)
		return err
	}, cdnWarmupDCs, cdnWarmupInterval)
}
