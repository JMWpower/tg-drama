package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"time"

	"tgdrama/internal/config"
	"tgdrama/internal/parser"
	"tgdrama/internal/rankings"
	"tgdrama/internal/storage"
	"tgdrama/internal/tgclient"
	"tgdrama/internal/web"
)

func main() {
	boot := time.Now()
	defer func() { log.Printf("[boot] 进程内总计 %s", time.Since(boot).Round(time.Millisecond)) }()
	configPath := flag.String("config", "", "配置文件路径（默认依次查找数据目录、可执行文件旁、当前目录下的 config.yaml）")
	port := flag.Int("port", 5278, "监听端口（被占用时自动向后顺延）")
	bind := flag.String("bind", "", "监听地址（插件宿主一般传 127.0.0.1）")
	lan := flag.Bool("lan", false, "对外提供访问：监听 0.0.0.0 并打印局域网入口")
	dataDir := flag.String("data", "", "数据目录（插件宿主传 getFilesDir()；桌面端默认在可执行文件旁）")
	compactOnly := flag.Bool("compact", false, "只压缩本地数据库（裁剪超长文案并 VACUUM），不连 Telegram、不启动服务")
	flag.Parse()

	// 记录哪些参数是显式传入的：没传时保持配置文件里的行为，传了则以命令行优先
	set := map[string]bool{}
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })

	customData := strings.TrimSpace(*dataDir)
	if customData != "" {
		customData = resolveDataDir(customData)
		if err := os.MkdirAll(customData, 0o755); err != nil {
			log.Fatalf("创建数据目录失败: %v", err)
		}
	}

	cfg, err := loadConfig(*configPath, customData, set["config"])
	if err != nil {
		log.Fatalf("加载配置失败: %v", err)
	}
	if customData != "" {
		cfg.Data.Dir = customData
	}
	if err := cfg.EnsureDirs(); err != nil {
		log.Fatalf("初始化数据目录失败: %v", err)
	}
	// 用户自加广告词（数据目录下的 ad_keywords.txt，每行一个，# 开头是注释）：
	// 解析时合并进内置菠菜/广告词表；文件改了最多 10 秒后自动生效，不用重启。
	// 文件不存在也行（没有额外词）。
	parser.SetAdKeywordsFile(filepath.Join(cfg.Data.Dir, "ad_keywords.txt"))
	log.Printf("Telegram 连接方式: MTProto（transport=%s，api_id=%d，走代理=%v）", cfg.Telegram.Transport, cfg.Telegram.APIID, cfg.Telegram.Proxy != "")

	store, err := storage.Open(cfg.DBPath())
	if err != nil {
		log.Fatalf("打开数据库失败: %v", err)
	}
	defer store.Close()
	log.Printf("[boot] 打开数据库 %s", time.Since(boot).Round(time.Millisecond))

	// -compact：只做本地库瘦身，不初始化 Telegram 客户端、不启动 Web 服务，
	// 适合在不动账号、不重新拉取任何数据的前提下把数据库收敛成索引。
	if *compactOnly {
		n, err := store.ForceCompactIndex()
		if err != nil {
			log.Fatalf("压缩索引失败: %v", err)
		}
		hidden, err := store.RecomputeHiddenShows()
		if err != nil {
			log.Printf("标记非短剧条目失败: %v", err)
		}
		log.Printf("压缩完成：裁剪 %d 条超长文案，隐藏 %d 个非短剧条目", n, hidden)
		return
	}

	started := time.Now()
	// 先行启动 Web 服务：重建媒体库映射（v55，10 万条来源约 30 秒，手机上更久）
	// 之前要等重建 + 维护 + Telegram 初始化 + 剧名评估全部做完才监听端口，
	// 插件宿主的健康检查等不及（约 15 秒判不健康，随后 SIGTERM），进程永远
	// 没机会提供服务就被杀掉重启，下次又从头重建，死循环。先监听一个
	// “正在启动”占位服务，健康检查立刻通过；全部就绪后再切到完整服务。
	addr := resolveAddr(*bind, *port, cfg.Server.Listen, *lan, set)
	ln, realPort, err := listenAvailable(addr, 40)
	if err != nil {
		log.Fatalf("端口不可用: %v", err)
	}
	writePortFile(cfg.Data.Dir, realPort)
	// 插件宿主按这一行读取实际端口，必须尽早输出
	fmt.Printf("[jk] port=%d\n", realPort)

	switcher := newSwitchableHandler(startingHandler())
	srv := &http.Server{
		Handler:           switcher,
		ReadHeaderTimeout: 15 * time.Second,
		// 空闲连接上限：只设 ReadHeaderTimeout 时慢速/空闲连接会一直占着。
		// WriteTimeout 不设：长视频流式传输本身就是长时间写出。
		IdleTimeout: 120 * time.Second,
	}
	go func() {
		log.Printf("媒体库 Web 服务已启动: http://%s（正在启动页，媒体库就绪后切换完整服务）", ln.Addr().String())
		if err := srv.Serve(ln); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Web 服务异常: %v", err)
		}
	}()

	// 基于原始消息按最新解析规则重建全库映射（版本化的一次性迁移）
	if err := store.RebuildFromRaw(parser.New()); err != nil {
		log.Printf("重建媒体库映射失败: %v", err)
	}
	rebuilt := time.Since(started)
	// 数据库只做索引：把历史遗留的完整文档 JSON 压成索引字段并回收空间。
	// 纯本地操作，不访问 Telegram；版本化只跑一次，新入库的数据本身已是精简格式。
	if n, err := store.CompactIndex(); err != nil {
		log.Printf("压缩索引失败: %v", err)
	} else if n > 0 {
		log.Printf("已压缩 %d 条原始消息的文档信息（去掉内联缩略图与冗余字段）", n)
	}
	// 启动维护（误拆剧合并、空集/空壳/垃圾标签清理、非短剧隐藏标记）：
	// 内容没变时按指纹直接跳过，见 storage.RunStartupMaintenance。
	// 某步失败时不记指纹，下次启动会再跑一次。
	maintStart := time.Now()
	skipped, err := store.RunStartupMaintenance()
	if err != nil {
		log.Printf("启动维护失败: %v", err)
	}
	if skipped {
		log.Printf("启动维护完成：重建 %s，维护已是最新、跳过（累计 %s）", rebuilt.Round(time.Millisecond), time.Since(boot).Round(time.Millisecond))
	} else {
		log.Printf("启动维护完成：重建 %s，维护 %s（累计 %s）", rebuilt.Round(time.Millisecond), time.Since(maintStart).Round(time.Millisecond), time.Since(boot).Round(time.Millisecond))
	}

	svc, err := tgclient.New(cfg, store)
	if err != nil {
		log.Fatalf("初始化 Telegram 客户端失败: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	go func() {
		// Run 内部自带退避重连：网络不可达时只会打日志，Web 服务始终可用；
		// 网络恢复或用户重新登录后自动继续，不需要重启宿主。
		if err := svc.Run(ctx); err != nil && ctx.Err() == nil {
			log.Printf("Telegram 客户端异常（Web 服务继续运行）: %v", err)
		}
	}()

	webSrv := web.NewServer(store, svc)
	// 图片缓存目录：没有真实封面的短剧生成占位图落盘，列表里不会出现空白卡
	webSrv.SetCacheDir(cfg.CacheDir())
	// 在线播放参数来自 config.yaml 的 stream 段：1MB 单线程顺序读取 + 128MB 内存块缓存
	// + 视频磁盘缓存（边播边落盘，重启有效；默认 2GB，可 disk_cache_mb: 0 关闭）
	webSrv.SetStreamOptions(cfg.Stream.ChunkKB, cfg.Stream.CacheMB, cfg.Stream.DiskCacheMB)
	// 外部榜单：每 12 小时抓一轮（结果落盘 rankings.json，重启不重抓），
	// 与本地片库匹配后由 /api/rankings 下发。抓取在后台进行，不拖慢启动。
	var rs *rankings.Service
	if cfg.Rankings.Enabled() {
		rs = rankings.New(store, cfg.Data.Dir,
			time.Duration(cfg.Rankings.IntervalHours)*time.Hour,
			time.Duration(cfg.Rankings.TimeoutSec)*time.Second,
			cfg.Rankings.Sources)
		// 榜单站点大多在墙外：直连会撞 DNS 污染，这里复用 Telegram 的代理链路
		rs.SetProxy(cfg.Telegram.Proxy)
		webSrv.SetRankings(rs)
		go rs.Start(ctx)
		log.Printf("排行榜抓取已启用：每 %d 小时一轮", cfg.Rankings.IntervalHours)
	}

	// 剧名可信度评估：低可信度剧名先按榜单标题匹配改名，匹配不上的进
	// 设置页手动匹配队列并从列表隐藏（搜索仍可见）。榜单快照先从磁盘读回
	// （首次启动还没有就跳过匹配、只评分入队；榜单抓完后刷新接口会再评一次）。
	// 评估完在后台启动站点搜索匹配：队列里的剧逐部去四个站点搜疑似词找正确名。
	if rs != nil {
		_ = rs.Load()
	}
	if matched, queued, err := webSrv.ReevaluateAndSearch(); err != nil {
		log.Printf("[review] 剧名可信度评估失败: %v", err)
	} else {
		log.Printf("[review] 剧名可信度评估完成：榜单匹配改名 %d 部，待手动匹配 %d 部，站点搜索匹配已在后台启动", matched, queued)
	}

	// 媒体库与评估全部就绪，把先行启动的占位服务切到完整服务
	switcher.Set(webSrv.Handler())
	log.Printf("媒体库已就绪，Web 服务切换到完整服务")
	// 拼音缓存后台预热：让用户第一次搜索也不用等现算（约 150ms），
	// 不拖慢启动——搜一次全库剧名后就全热了
	go store.WarmPinyinCache()

	if *lan {
		for _, ip := range lanAddresses() {
			log.Printf("局域网访问: http://%s:%d", ip, realPort)
		}
	}

	<-ctx.Done()
	log.Println("正在关闭服务...")
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	_ = srv.Shutdown(shutdownCtx)
	log.Println("已退出")
}

// switchableHandler 启动时先返回占位服务、就绪后原子切换到完整服务。
// net/http 每次请求都会读 Server.Handler，但直接改 Handler 字段有数据竞争，
// 这里用 atomic.Pointer 做一次无锁切换。
type switchableHandler struct {
	current atomic.Pointer[http.Handler]
}

func newSwitchableHandler(h http.Handler) *switchableHandler {
	s := &switchableHandler{}
	s.current.Store(&h)
	return s
}

func (s *switchableHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h := s.current.Load(); h != nil {
		(*h).ServeHTTP(w, r)
		return
	}
	http.Error(w, "starting", http.StatusServiceUnavailable)
}

func (s *switchableHandler) Set(h http.Handler) {
	s.current.Store(&h)
}

// startingHandler 启动占位服务：媒体库重建/评估完成前，首页返回 200 的
// “正在启动”页（2 秒自动刷新），接口返回 503，让插件宿主的健康检查
// 立刻通过，不会在启动中途杀掉进程。
func startingHandler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasPrefix(r.URL.Path, "/api/") {
			w.Header().Set("Content-Type", "application/json")
			w.WriteHeader(http.StatusServiceUnavailable)
			_, _ = w.Write([]byte(`{"ok":false,"error":"starting"}`))
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = w.Write([]byte(`<!DOCTYPE html><html><head><meta charset="utf-8"><meta http-equiv="refresh" content="2"><title>正在启动</title></head><body><p>正在启动，请稍候…</p></body></html>`))
	})
}

// loadConfig 按优先级加载配置：显式 -config > 数据目录/config.yaml > 可执行文件旁 > 当前目录，全都没有则用内置默认配置（插件环境常见）。
func loadConfig(path, dataDir string, explicit bool) (*config.Config, error) {
	if explicit {
		return config.Load(path)
	}
	var cands []string
	if dataDir != "" {
		cands = append(cands, filepath.Join(dataDir, "config.yaml"))
	}
	if exe, err := os.Executable(); err == nil && exe != "" {
		cands = append(cands, filepath.Join(filepath.Dir(exe), "config.yaml"))
	}
	cands = append(cands, "config.yaml")
	for _, p := range cands {
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			cfg, err := config.Load(p)
			if err != nil {
				return nil, err
			}
			log.Printf("使用配置文件: %s", p)
			return cfg, nil
		}
	}
	log.Printf("未找到 config.yaml，使用内置默认配置（MTProto，默认 Telegram Desktop 官方凭证）")
	return config.Default(), nil
}

// resolveAddr 决定监听地址：-lan 优先；显式 -port/-bind 只覆盖
// 对应字段；否则沿用配置里的 listen。
// 旧实现只要传了 -bind 就连端口也丢掉、强制回默认 5278。
func resolveAddr(bind string, port int, listen string, lan bool, set map[string]bool) string {
	if lan {
		return net.JoinHostPort("0.0.0.0", strconv.Itoa(port))
	}
	if set["port"] || set["bind"] {
		host, portStr, err := net.SplitHostPort(listen)
		if err == nil {
			if !set["bind"] {
				bind = host
			}
			if !set["port"] {
				if p, err := strconv.Atoi(portStr); err == nil {
					port = p
				}
			}
		}
		return net.JoinHostPort(bind, strconv.Itoa(port))
	}
	if listen != "" {
		return listen
	}
	return net.JoinHostPort(bind, strconv.Itoa(port))
}

// listenAvailable 从 addr 开始尝试监听，端口被占用时依次向后顺延。
func listenAvailable(addr string, tries int) (net.Listener, int, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return nil, 0, err
	}
	start, err := strconv.Atoi(portStr)
	if err != nil {
		return nil, 0, err
	}
	var lastErr error
	for i := 0; i < tries; i++ {
		p := start + i
		if p > 65535 {
			break
		}
		ln, err := net.Listen("tcp", net.JoinHostPort(host, strconv.Itoa(p)))
		if err == nil {
			return ln, p, nil
		}
		lastErr = err
	}
	return nil, 0, lastErr
}

// resolveDataDir 展开数据目录：相对路径按当前目录解析。
func resolveDataDir(dir string) string {
	if abs, err := filepath.Abs(dir); err == nil {
		return abs
	}
	return dir
}

// writePortFile 把实际监听端口写进数据目录，供宿主读取（插件宿主也会读 stdout 的 [jk] port=）。
func writePortFile(dir string, port int) {
	path := filepath.Join(dir, "port.txt")
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(port)), 0o644); err != nil {
		log.Printf("写入端口文件失败: %v", err)
		return
	}
	if err := os.Rename(tmp, path); err != nil {
		log.Printf("写入端口文件失败: %v", err)
	}
}

// lanAddresses 返回本机局域网 IPv4，家用网段优先。
func lanAddresses() []string {
	addrs, err := net.InterfaceAddrs()
	if err != nil {
		return nil
	}
	var out []string
	for _, addr := range addrs {
		var ip net.IP
		switch v := addr.(type) {
		case *net.IPNet:
			ip = v.IP
		case *net.IPAddr:
			ip = v.IP
		}
		if ip == nil || ip.IsLoopback() {
			continue
		}
		if v4 := ip.To4(); v4 != nil {
			out = append(out, v4.String())
		}
	}
	return out
}
