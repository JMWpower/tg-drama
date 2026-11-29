package storage

import (
	"fmt"
	"log"
)

// 启动维护：每次启动都要跑一遍的库内整理（误拆剧合并、空集/空壳清理、
// 垃圾标签清理、非短剧隐藏标记）。这些步骤都是库内容的纯函数，
// 内容没变时重算一遍的结果必然相同——所以用指纹跳过。
//
// maintenanceVersion 指纹版本：合并/隐藏/标签的判定规则改了就 +1，
// 强制下次启动重算一次（与 rebuildVersion / compactIndexVersion 同一模式）。
const maintenanceVersion = "1"

// MaintenanceFingerprint 库内容的轻量指纹：维护步骤读到的每张表都要算进来，
// 否则新数据到了却跳过维护，隐藏标记就会过期：
//
//   - shows/episodes：条数 + 最大更新时间（新集入库会碰 shows.updated_at）
//   - sources/show_photos：条数 + 最大 id（新来源只插行，不碰 shows.updated_at，
//     但它的文案会影响隐藏判定，必须算进来）
//   - tags/show_tags/favorites：条数
//   - chats：启用频道数 + id 之和（关频道会改变可播来源，隐藏/合并结果跟着变）
//
// 刻意不含 shows.hidden（那是维护自己写出的结果，含了会自失效），
// 也不含 history（维护不读观看历史）。
func (d *DB) MaintenanceFingerprint() (string, error) {
	var shows, showsMax, eps, epsMax, srcs, srcsMax, photos, photosMax int64
	var tags, showTags, favs, liveChats, liveSum int64
	err := d.db.QueryRow(`SELECT
(SELECT COUNT(*) FROM shows),
(SELECT COALESCE(MAX(updated_at), 0) FROM shows),
(SELECT COUNT(*) FROM episodes),
(SELECT COALESCE(MAX(updated_at), 0) FROM episodes),
(SELECT COUNT(*) FROM sources),
(SELECT COALESCE(MAX(id), 0) FROM sources),
(SELECT COUNT(*) FROM show_photos),
(SELECT COALESCE(MAX(id), 0) FROM show_photos),
(SELECT COUNT(*) FROM tags),
(SELECT COUNT(*) FROM show_tags),
(SELECT COUNT(*) FROM favorites),
(SELECT COUNT(*) FROM chats WHERE enabled = 1),
(SELECT COALESCE(SUM(id), 0) FROM chats WHERE enabled = 1)`).Scan(
		&shows, &showsMax, &eps, &epsMax, &srcs, &srcsMax, &photos, &photosMax,
		&tags, &showTags, &favs, &liveChats, &liveSum)
	if err != nil {
		return "", err
	}
	return fmt.Sprintf("m%s-%d-%d-%d-%d-%d-%d-%d-%d-%d-%d-%d-%d-%d",
		maintenanceVersion, shows, showsMax, eps, epsMax, srcs, srcsMax,
		photos, photosMax, tags, showTags, favs, liveChats, liveSum), nil
}

func maintenanceKVKey() string { return "maintenance_fp_v" + maintenanceVersion }

// MaintenanceNeeded 内容指纹与上次维护后记录的是否一致。
// 一致时启动维护可以直接跳过；不一致（或从没跑过）时返回 false + 当前指纹。
func (d *DB) MaintenanceNeeded() (needed bool, fingerprint string, err error) {
	fingerprint, err = d.MaintenanceFingerprint()
	if err != nil {
		return true, "", err
	}
	done, ok, err := d.GetKV(maintenanceKVKey())
	if err != nil {
		return true, fingerprint, err
	}
	return !(ok && done == fingerprint), fingerprint, nil
}

// RunStartupMaintenance 跑一遍启动维护；内容没变时直接跳过（返回 skipped=true）。
// 只有全部步骤都成功才记录指纹：某步失败时下次启动会再跑一次，而不是
// 把半成品当成「已维护」。
func (d *DB) RunStartupMaintenance() (skipped bool, err error) {
	needed, fp, err := d.MaintenanceNeeded()
	if err != nil {
		return false, err
	}
	if !needed {
		log.Printf("启动维护已是最新（指纹 %s），跳过", fp)
		return true, nil
	}
	if err := d.MergeDuplicateShows(); err != nil {
		log.Printf("合并重复短剧失败: %v", err)
		return false, err
	}
	if err := d.DeleteEmptyEpisodes(); err != nil {
		log.Printf("清理空集失败: %v", err)
		return false, err
	}
	if err := d.CleanJunkTags(); err != nil {
		log.Printf("清理标签失败: %v", err)
		return false, err
	}
	if err := d.CleanupEmptyShows(); err != nil {
		log.Printf("清理空壳短剧失败: %v", err)
		return false, err
	}
	if _, err := d.RecomputeHiddenShows(); err != nil {
		log.Printf("标记非短剧条目失败: %v", err)
		return false, err
	}
	if err := d.SetKV(maintenanceKVKey(), fp); err != nil {
		return false, err
	}
	return false, nil
}
