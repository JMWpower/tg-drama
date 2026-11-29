package web

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"tgdrama/internal/rankings"
	"tgdrama/internal/storage"
)

// 站点搜索匹配后台任务：疑似词搜四个站点，够像自动改名，只是可能就存建议。
// 搜索站点全部指到本地 httptest 服务器（按路径返回不同的结果页）。
// yeguoEncryptTest 仅供 TestSearchMatchQueue：用野果前端的同一套密钥
// （rankings.yeguoCryptKey/yeguoCryptIV）加密一段搜索结果。
// 密钥是它前端 JS 里的公开配置，这里直接写死以便构造 fixture。
func yeguoEncryptTest(plain string) (string, error) {
	block, err := aes.NewCipher([]byte("2acf7e91e9864673"))
	if err != nil {
		return "", err
	}
	b := []byte(plain)
	pad := aes.BlockSize - len(b)%aes.BlockSize
	padded := append(append([]byte{}, b...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte("1c29882d3ddfcfd6")).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(out), nil
}

func TestSearchMatchQueue(t *testing.T) {
	srv, store := newTestServerRaw(t)

	pad := func(s string) string {
		// httpGet 要求响应 ≥1024 字节，夹具不够长时补空白。
		for len(s) < 1200 {
			s += "<!-- pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad -->"
		}
		return s
	}
	hg := pad(`<html><body><div class="hg-search-results"><div class="hg-card-grid">
<div class="hg-drama-card" data-track-title="秘密教学"><div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/123/">秘密教学</a></div></div></div>
<div class="hg-drama-card" data-track-title="秘密教学（新）"><div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/124/">秘密教学（新）</a></div></div></div>
</div></div></body></html>`)
	ht := pad(`<html><body>
<article class="drama-card"><div class="card-info"><div><a href="/drama/2232/"><h3>秘密教学</h3></a></div></div></article>
<article class="drama-card"><div class="card-info"><div><a href="/drama/2233/"><h3>秘密教学背后的家庭成长</h3></a></div></div></article>
</body></html>`)
	hg2 := pad(`<html><body><main>
<div class="sr-b"><h2><a href="/detail/3237/">秘密教学</a></h2></div>
<div class="sr-b"><h2><a href="/detail/2481/">子豪的秘密教学</a></h2></div>
</main></body></html>`)
	// 野果加密 API 的响应：用它前端的同一套密钥加密一段搜索结果。
	yeguoEnc, err := yeguoEncryptTest(`{"data":{"keyword":"秘密教学","total":3,"list":[{"id":3122,"title":"秘密教学"},{"id":3422,"title":"秘密教学（黄瓜版）"},{"id":3453,"title":"子豪的秘密教学"}]}}`)
	if err != nil {
		t.Fatalf("yeguo encrypt: %v", err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api.php/api/search/result":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"errcode":0,"timestamp":1795768240,"data":%q}`, yeguoEnc)
		case strings.HasPrefix(r.URL.Path, "/search/video/"):
			fmt.Fprint(w, hg)
		case r.URL.Path == "/search/" && r.URL.Query().Get("q") != "":
			fmt.Fprint(w, ht)
		case strings.HasPrefix(r.URL.Path, "/search/"):
			fmt.Fprint(w, hg2)
		default:
			http.NotFound(w, r)
		}
	}))
	defer ts.Close()

	rs := rankings.New(nil, t.TempDir(), 12*time.Hour, 5*time.Second, nil)
	for _, k := range []string{"yeguo", "dj51", "huangguoai", "huangtao", "huangguo"} {
		rs.SetSearchBaseURL(k, ts.URL)
	}
	srv.SetRankings(rs)

	chatID, err := store.UpsertChat(&storage.Chat{TgChatID: 100, Name: "测试频道", Enabled: true})
	if err != nil {
		t.Fatalf("upsert chat: %v", err)
	}
	mk := func(name string) int64 {
		t.Helper()
		id, _, err := store.UpsertShow(name, name)
		if err != nil {
			t.Fatalf("upsert %q: %v", name, err)
		}
		ep, _, err := store.UpsertEpisode(id, 1)
		if err != nil {
			t.Fatalf("upsert ep: %v", err)
		}
		if _, _, err := store.UpsertSource(&storage.Source{EpisodeID: ep, ChatID: chatID, MessageID: int(id) * 100, FileName: "a.mp4", FileSize: 100, Mime: "video/mp4"}); err != nil {
			t.Fatalf("upsert source: %v", err)
		}
		return id
	}
	// 「秘密教学 合集」：去装饰变体精确命中「秘密教学」→ 自动改名。
	renameID := mk("秘密教学 合集")
	// 「秘密教」：截断名，与「秘密教学」Dice 0.8，多站一致也只给建议（封顶 0.84）。
	suggestID := mk("秘密教")
	// 「不存在的剧名XYZ」：搜到的候选都不像 → 留在队列，无建议。
	nomatchID := mk("不存在的剧名XYZ")

	if _, queued, err := srv.ReevaluateShowNames(); err != nil {
		t.Fatalf("reevaluate: %v", err)
	} else if queued != 3 {
		t.Fatalf("queued = %d, want 3", queued)
	}

	renamed, suggested := srv.SearchMatchQueue(context.Background())
	if renamed != 1 || suggested != 1 {
		t.Fatalf("SearchMatchQueue = renamed %d suggested %d, want 1/1", renamed, suggested)
	}
	sh, _ := store.GetShow(renameID)
	if sh.Name != "秘密教学" || sh.ReviewState != storage.ReviewStateConfirmed {
		t.Fatalf("auto-renamed show = %+v, want name 秘密教学 + 已确认", sh)
	}
	// 建议持久化在库里（手动匹配已移除，不再有接口展示它）。
	entries, err := store.ListReviewQueue()
	if err != nil {
		t.Fatalf("ListReviewQueue: %v", err)
	}
	if len(entries) != 2 {
		t.Fatalf("queue = %d, want 2（改名 1 部出队）", len(entries))
	}
	var sug *storage.ReviewQueueEntry
	for i := range entries {
		if entries[i].Show.ID == suggestID {
			sug = &entries[i]
		}
		if entries[i].Show.ID == nomatchID && entries[i].Suggestion != "" {
			t.Fatalf("不匹配的剧不应有建议，得到 %q", entries[i].Suggestion)
		}
	}
	if sug == nil {
		t.Fatalf("截断名「秘密教」应在队列里")
	}
	if sug.Suggestion != "秘密教学" || sug.SuggestionScore < 0.83 || sug.SuggestionScore > 0.85 {
		t.Fatalf("suggestion = %q %.3f, want 秘密教学 ~0.84", sug.Suggestion, sug.SuggestionScore)
	}
	// 回归：改名确认的剧下次评估不再被打回队列（两字名天生低可信度，
	// 若 review_state 还是 ''，重启评估会把它重新入队、反复改名）。
	if _, queued, err := srv.ReevaluateShowNames(); err != nil {
		t.Fatalf("reevaluate: %v", err)
	} else if queued != 2 {
		t.Fatalf("再评估后 queued = %d, want 2（已改名的不回队）", queued)
	}
}
