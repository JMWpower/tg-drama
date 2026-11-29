package storage

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// seedLargeDB 造一个接近真实小库的数据库：400 部剧、约 2600 集、约 5000 来源、
// 200 张预览图。文案混合「《》标题」「社交搬运」「空文案」，名字混合正常、
// 单集非短剧、带集号误拆三种——正好覆盖启动维护的各条判定路径。
// 直接拼 SQL 批量插入（走 Upsert* 的话每行 2 次查询，种子本身就成了瓶颈）。
func seedLargeDB(t testing.TB, d *DB, shows int) {
	t.Helper()
	tx, err := d.db.Begin()
	if err != nil {
		t.Fatal(err)
	}
	defer tx.Rollback()
	if _, err := tx.Exec(`INSERT INTO chats (tg_chat_id, name, enabled, created_at) VALUES (100, '测试频道', 1, 1000)`); err != nil {
		t.Fatal(err)
	}
	now := time.Now().Unix()
	// shows：分批插入，每批 100 行
	showVals := []string{}
	showArgs := []any{}
	epVals := []string{}
	epArgs := []any{}
	srcVals := []string{}
	srcArgs := []any{}
	photoVals := []string{}
	photoArgs := []any{}
	epID := int64(0)
	srcID := int64(0)
	msgID := 10000
	for i := 1; i <= shows; i++ {
		var name, norm string
		switch i % 10 {
		case 0:
			name, norm = fmt.Sprintf("演唱会%d", i), fmt.Sprintf("演唱会%d", i)
		case 1:
			name, norm = fmt.Sprintf("剧名%d第5集", i), fmt.Sprintf("剧名%d第5集", i)
		default:
			name, norm = fmt.Sprintf("剧名%d", i), fmt.Sprintf("剧名%d", i)
		}
		showVals = append(showVals, "(?,?,?,?)")
		showArgs = append(showArgs, name, norm, now, now)
		if len(showVals) == 100 || i == shows {
			q := "INSERT INTO shows (name, norm_name, created_at, updated_at) VALUES " + strings.Join(showVals, ",")
			if _, err := tx.Exec(q, showArgs...); err != nil {
				t.Fatal(err)
			}
			showVals = showVals[:0]
			showArgs = showArgs[:0]
		}
		eps := i%12 + 1
		for e := 1; e <= eps; e++ {
			epID++
			epVals = append(epVals, "(?,?,?,?)")
			epArgs = append(epArgs, i, e, now, now)
			srcs := 2
			if e%3 == 0 {
				srcs = 1
			}
			for s := 0; s < srcs; s++ {
				srcID++
				msgID++
				var caption string
				switch (i + e + s) % 5 {
				case 0:
					caption = fmt.Sprintf("推特福利 %s 第%d集", name, e)
				case 1:
					caption = ""
				default:
					caption = fmt.Sprintf("《%s》第%d集 更新", name, e)
				}
				srcVals = append(srcVals, "(?,?,?,?,?,?,?,?,?,?)")
				srcArgs = append(srcArgs, epID, 1, msgID, 0, 0, "test.mp4", 1<<20, caption, "pending", now)
				if len(srcVals) == 200 {
					// 来源引用剧集行、剧集引用短剧行：按 shows → episodes → sources
					// 的顺序把攒着的批次先落库，外键才对得上
					if len(showVals) > 0 {
						q := "INSERT INTO shows (name, norm_name, created_at, updated_at) VALUES " + strings.Join(showVals, ",")
						if _, err := tx.Exec(q, showArgs...); err != nil {
							t.Fatal(err)
						}
						showVals = showVals[:0]
						showArgs = showArgs[:0]
					}
					if len(epVals) > 0 {
						q := "INSERT INTO episodes (show_id, episode_no, created_at, updated_at) VALUES " + strings.Join(epVals, ",")
						if _, err := tx.Exec(q, epArgs...); err != nil {
							t.Fatal(err)
						}
						epVals = epVals[:0]
						epArgs = epArgs[:0]
					}
					q := "INSERT INTO sources (episode_id, chat_id, message_id, grouped_id, segment_index, file_name, file_size, caption, download_status, created_at) VALUES " + strings.Join(srcVals, ",")
					if _, err := tx.Exec(q, srcArgs...); err != nil {
						t.Fatal(err)
					}
					srcVals = srcVals[:0]
					srcArgs = srcArgs[:0]
				}
			}
			if len(epVals) == 200 {
				if len(showVals) > 0 {
					q := "INSERT INTO shows (name, norm_name, created_at, updated_at) VALUES " + strings.Join(showVals, ",")
					if _, err := tx.Exec(q, showArgs...); err != nil {
						t.Fatal(err)
					}
					showVals = showVals[:0]
					showArgs = showArgs[:0]
				}
				q := "INSERT INTO episodes (show_id, episode_no, created_at, updated_at) VALUES " + strings.Join(epVals, ",")
				if _, err := tx.Exec(q, epArgs...); err != nil {
					t.Fatal(err)
				}
				epVals = epVals[:0]
				epArgs = epArgs[:0]
			}
		}
		if i%2 == 0 {
			photoVals = append(photoVals, "(?,?,?,?,?)")
			photoArgs = append(photoArgs, i, 1, msgID+i, 1000+i, now)
		}
	}
	if len(epVals) > 0 {
		q := "INSERT INTO episodes (show_id, episode_no, created_at, updated_at) VALUES " + strings.Join(epVals, ",")
		if _, err := tx.Exec(q, epArgs...); err != nil {
			t.Fatal(err)
		}
	}
	if len(srcVals) > 0 {
		q := "INSERT INTO sources (episode_id, chat_id, message_id, grouped_id, segment_index, file_name, file_size, caption, download_status, created_at) VALUES " + strings.Join(srcVals, ",")
		if _, err := tx.Exec(q, srcArgs...); err != nil {
			t.Fatal(err)
		}
	}
	if len(photoVals) > 0 {
		q := "INSERT INTO show_photos (show_id, chat_id, message_id, doc_id, created_at) VALUES " + strings.Join(photoVals, ",")
		if _, err := tx.Exec(q, photoArgs...); err != nil {
			t.Fatal(err)
		}
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
}

// TestStartupMaintenanceTiming 启动维护的耗时与幂等：
// 第 1 次（内容变了）全量跑，第 2 次指纹不变必须跳过且隐藏数一致。
func TestStartupMaintenanceTiming(t *testing.T) {
	path := os.Getenv("TGDRAMA_BENCH_DB")
	if path == "" {
		path = filepath.Join(t.TempDir(), "test.db")
	} else {
		_ = os.MkdirAll(filepath.Dir(path), 0o755)
		_ = os.Remove(path)
	}
	d, err := Open(path)
	if err != nil {
		t.Fatal(err)
	}
	defer d.Close()
	shows := 400
	if v := os.Getenv("TGDRAMA_BENCH_SHOWS"); v != "" {
		fmt.Sscanf(v, "%d", &shows)
	}
	seedLargeDB(t, d, shows)

	start := time.Now()
	skipped, err := d.RunStartupMaintenance()
	if err != nil {
		t.Fatal(err)
	}
	first := time.Since(start)
	if skipped {
		t.Fatal("第 1 次维护不应跳过")
	}
	hidden1 := d.CountHiddenShows()

	start = time.Now()
	skipped, err = d.RunStartupMaintenance()
	if err != nil {
		t.Fatal(err)
	}
	second := time.Since(start)
	if !skipped {
		t.Fatal("第 2 次内容没变，维护应跳过")
	}
	if hidden2 := d.CountHiddenShows(); hidden2 != hidden1 {
		t.Fatalf("跳过维护后隐藏数变了: %d -> %d", hidden1, hidden2)
	}
	t.Logf("启动维护：首次 %s，内容不变时第 2 次 %s（隐藏 %d 部）", first.Round(time.Millisecond), second.Round(time.Millisecond), hidden1)

	// 新数据到了必须重新跑：加一部剧，指纹要变
	if _, _, err := d.UpsertShow("新剧", "新剧"); err != nil {
		t.Fatal(err)
	}
	needed, _, err := d.MaintenanceNeeded()
	if err != nil || !needed {
		t.Fatalf("新数据入库后应需要维护，needed=%v err=%v", needed, err)
	}
}

// BenchmarkListShows 首屏列表（30 部）的耗时，回归用。
func BenchmarkListShows(b *testing.B) {
	d, err := Open(filepath.Join(b.TempDir(), "test.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	seedLargeDB(b, d, 2000)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := d.ListShows("", "", 30, 0); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkRecomputeHiddenShows 只测最贵的单步（隐藏重算），回归用。
func BenchmarkRecomputeHiddenShows(b *testing.B) {
	d, err := Open(filepath.Join(b.TempDir(), "test.db"))
	if err != nil {
		b.Fatal(err)
	}
	defer d.Close()
	seedLargeDB(b, d, 400)
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if _, err := d.RecomputeHiddenShows(); err != nil {
			b.Fatal(err)
		}
	}
}
