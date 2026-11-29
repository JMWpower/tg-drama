package parser

import "testing"

// 连发的多集帖子（第14-15集 / 第16-17集 …）会被 Telegram 合成一个相册，
// 每条视频自带 caption：集号必须以本条 caption 为准，不能按组内序号偏移。
func TestAlbumConsecutiveCaptions(t *testing.T) {
	r := NewAlbumResolver()
	caps := []string{"《母上攻略》第14-15集 连载中 全系列完整版 #ai #母上攻略",
		"《母上攻略》第16-17集 连载中 全系列完整版 #ai #母上攻略",
		"《母上攻略》第18-19集 连载中 全系列完整版 #ai #母上攻略"}
	want := []int{14, 16, 18}
	for pos, c := range caps {
		p, err := New().Parse(c, "")
		if err != nil {
			t.Fatalf("%q: %v", c, err)
		}
		if got := r.Resolve(6, 555, p, true, "", pos); got != want[pos] {
			t.Errorf("pos %d: got %d, want %d", pos, got, want[pos])
		}
	}
}

// 一条共享 caption 声明范围时，组内各成员仍按序号落集。
func TestAlbumSharedRangeStillSequential(t *testing.T) {
	r := NewAlbumResolver()
	p, err := New().Parse("【我的妈妈是体育教师】EP5-8 完整剧集", "")
	if err != nil {
		t.Fatal(err)
	}
	for pos, want := range map[int]int{0: 5, 1: 6, 2: 7, 3: 8} {
		if got := r.Resolve(6, 777, p, true, "", pos); got != want {
			t.Errorf("pos %d: got %d, want %d", pos, got, want)
		}
	}
}

// 逗号并列的多集声明（「第16集，第17集」）同样是范围：共享 caption 的
// 相册按组内序号分集，两个视频分别落到 16、17 集，而不是都算成第 16 集。
func TestAlbumSharedCommaListRange(t *testing.T) {
	r := NewAlbumResolver()
	p, err := New().Parse("动漫短剧：死灵法师！我即是天灾 (2026) 第16集，第17集", "")
	if err != nil {
		t.Fatal(err)
	}
	if p.EpisodeNo != 16 || p.EpEnd != 17 {
		t.Fatalf("集号 = %d-%d，期望 16-17", p.EpisodeNo, p.EpEnd)
	}
	for pos, want := range map[int]int{0: 16, 1: 17} {
		if got := r.Resolve(7, 888, p, true, "", pos); got != want {
			t.Errorf("pos %d: got %d, want %d", pos, got, want)
		}
	}
}
