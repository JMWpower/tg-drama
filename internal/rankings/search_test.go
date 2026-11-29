package rankings

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"
)

const hgSearchHTML = `<html><body>
<div class="hg-search-results"><div class="hg-card-grid">
<div class="hg-drama-card" data-track-title="秘密教学">
  <div class="hg-drama-card__cover"><a href="/video/123/"><img src="x.jpg"></a></div>
  <div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/123/">秘密教学</a></div></div>
</div>
<div class="hg-drama-card" data-track-title="秘密教学（新）">
  <div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/124/">秘密教学（新）</a></div></div>
</div>
<div class="hg-drama-card">
  <div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/125/">无属性标题</a></div></div>
</div>
</div></div>
<div class="hg-drama-card" data-track-title="页面其他位置的推荐剧">
  <div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/999/">页面其他位置的推荐剧</a></div></div>
</div>
</body></html>`

func TestParseHGSearch(t *testing.T) {
	got := parseHGSearch([]byte(hgSearchHTML), "https://51djweb.com/search/video/xxx/")
	if len(got) != 3 {
		t.Fatalf("应解析到 3 条（结果区内），得到 %d: %+v", len(got), got)
	}
	if got[0].Title != "秘密教学" || got[0].URL != "https://51djweb.com/video/123/" {
		t.Fatalf("第一条不对: %+v", got[0])
	}
	if got[1].Title != "秘密教学（新）" {
		t.Fatalf("第二条不对: %+v", got[1])
	}
	if got[2].Title != "无属性标题" {
		t.Fatalf("无 data-track-title 时应用标题文本: %+v", got[2])
	}
	for _, c := range got {
		if c.Title == "页面其他位置的推荐剧" {
			t.Fatalf("结果区外的推荐卡不应算进来: %+v", c)
		}
	}
}

const huangtaoSearchHTML = `<html><body>
<article class="drama-card">
  <a class="poster-link" href="/drama/33808/"><img src="x.jpg"></a>
  <div class="card-info"><div>
    <a href="/drama/33808/"><h3>法袍之下 </h3></a>
    <p>AI漫剧 · 奇幻</p>
  </div></div>
</article>
<article class="drama-card">
  <div class="card-info"><div>
    <a href="/drama/2232/"><h3>秘密教学</h3></a>
  </div></div>
</article>
</body></html>`

func TestParseHuangtaoSearch(t *testing.T) {
	got := parseHuangtaoSearch([]byte(huangtaoSearchHTML), "https://aihuangdou.com/search/?q=xxx")
	if len(got) != 2 {
		t.Fatalf("应解析到 2 条，得到 %d: %+v", len(got), got)
	}
	if got[0].Title != "法袍之下" || got[0].URL != "https://aihuangdou.com/drama/33808/" {
		t.Fatalf("第一条不对: %+v", got[0])
	}
	if got[1].Title != "秘密教学" {
		t.Fatalf("第二条不对: %+v", got[1])
	}
}

const huangguoSearchHTML = `<html><body><main>
<div class="sr-b"><h2><a href="/detail/1266/">秘密教学（新）</a></h2><p class="sr-m"><b>8.5分</b>AI短剧 · 更新至30集</p></div>
<div class="sr-b"><h2><a href="/detail/3237/">秘密教学</a></h2><p class="sr-m"><b>8.0分</b>AI短剧 · 更新至20集</p></div>
<div class="sr-b"><h2>相关帖子</h2></div>
</main></body></html>`

func TestParseHuangguoSearch(t *testing.T) {
	got := parseHuangguoSearch([]byte(huangguoSearchHTML), "https://g3vyeo.fmprunmzd.cc/search/xxx/")
	if len(got) != 2 {
		t.Fatalf("应解析到 2 条（无链接的 h2 不算），得到 %d: %+v", len(got), got)
	}
	if got[0].Title != "秘密教学（新）" || got[0].URL != "https://g3vyeo.fmprunmzd.cc/detail/1266/" {
		t.Fatalf("第一条不对: %+v", got[0])
	}
	if got[1].Title != "秘密教学" {
		t.Fatalf("第二条不对: %+v", got[1])
	}
}

func TestMatchSearchCandidates(t *testing.T) {
	// 精确命中：多站返回同一正确名，得 1.0。
	title, score, sites := MatchSearchCandidates("秘密教学", []SearchCandidate{
		{Title: "秘密教学", URL: "u1", Source: "dj51,huangguoai"},
		{Title: "秘密教学（新）", URL: "u2", Source: "huangguo"},
		{Title: "家庭秘密教学", URL: "u3", Source: "huangtao"},
	})
	if title != "秘密教学" || score != 1 || len(sites) != 2 {
		t.Fatalf("精确命中应得 1.0 且带 2 个站，得到 %q %.2f %v", title, score, sites)
	}
	// 多站验证：同一候选在 2 个站出现，Dice 0.8 + 0.1 = 0.9，
	// 但基础分 <0.85，封顶 0.84——只做建议，不自动改名。
	title, score, _ = MatchSearchCandidates("死灵法", []SearchCandidate{
		{Title: "死灵法师", URL: "u1", Source: "dj51,huangguoai"},
		{Title: "死灵法师之崛起", URL: "u2", Source: "huangtao"},
	})
	if title != "死灵法师" || score < 0.83 || score > 0.85 {
		t.Fatalf("多站验证应封顶 0.84，得到 %q %.3f", title, score)
	}
	// 季数保护：本地「有五个姐姐的我」无季号，候选「有五个姐姐的我 第二季」，
	// 即使多站返回也不加分，且封顶 0.84，绝不能自动改名。
	title, score, _ = MatchSearchCandidates("有五个姐姐的我", []SearchCandidate{
		{Title: "有五个姐姐的我 第二季", URL: "u1", Source: "dj51,huangguoai,huangtao"},
	})
	if title != "有五个姐姐的我 第二季" || score > 0.84 {
		t.Fatalf("季数对不上应封顶 0.84，得到 %q %.3f", title, score)
	}
	// 季号相同：第二季对第二季，精确命中 1.0。
	title, score, _ = MatchSearchCandidates("有五个姐姐的我 第二季", []SearchCandidate{
		{Title: "有五个姐姐的我 第二季", URL: "u1", Source: "dj51"},
	})
	if title != "有五个姐姐的我 第二季" || score != 1 {
		t.Fatalf("季号相同应精确命中 1.0，得到 %q %.3f", title, score)
	}
	// 无候选。
	if _, score, _ := MatchSearchCandidates("某剧", nil); score != 0 {
		t.Fatalf("无候选应为 0，得到 %.3f", score)
	}
}

func TestSeasonOf(t *testing.T) {
	cases := map[string]int{
		"有五个姐姐的我第二季":         2,
		"有五个姐姐的我 第2季":        2,
		"万妖图录第十一季":           11,
		"我转生成了毒液第2季":         2,
		"聚宝仙盆之杂灵根才是真boss十二季": 12,
		"某剧二十季":              20,
		"某剧二十一季":             21,
		"某剧二十五季":             25,
		"某剧九十九季":             99,
	}
	for name, want := range cases {
		n, ok := seasonOf(name)
		if !ok || n != want {
			t.Fatalf("%q 应为第 %d 季，得到 %d（%v）", name, want, n, ok)
		}
	}
	if _, ok := seasonOf("秘密教学"); ok {
		t.Fatalf("无季号的名字不应解析出季号")
	}
}

func TestSearchQuery(t *testing.T) {
	// 引流尾巴应被剥掉，搜核心词（归一化会去掉空格）。
	if q := SearchQuery("重生 丑小鸭逆袭成了万人迷第二季 更多最新点这里"); q != "重生丑小鸭逆袭成了万人迷第二季" {
		t.Fatalf("引流尾巴应剥掉，得到 %q", q)
	}
	if q := SearchQuery("今天的體操時間 把想看的剧名发给机器人 也能直接找"); q != "今天的体操时间" {
		t.Fatalf("机器人引流尾巴应剥掉，得到 %q", q)
	}
	if q := SearchQuery("把想看的剧名发给机器人 也能直接找"); q != "" {
		t.Fatalf("只剩引流话术的应不搜，得到 %q", q)
	}
	// 装饰后缀（合集）应被剥掉，搜核心名；整名虽被判为垃圾名，
	// 但核心是真剧名，值得搜。
	if q := SearchQuery("秘密教学 合集"); q != "秘密教学" {
		t.Fatalf("装饰后缀应剥掉，得到 %q", q)
	}
	// 繁体折叠成简体。
	if q := SearchQuery("樂園觸手"); q != "乐园触手" {
		t.Fatalf("繁体应折叠成简体，得到 %q", q)
	}
	// 垃圾名不搜。
	if q := SearchQuery("完整版"); q != "" {
		t.Fatalf("垃圾名应不搜，得到 %q", q)
	}
}

// padSearchFixture httpGet 要求响应 ≥1024 字节，夹具不够长时补空白注释。
func padSearchFixture(s string) string {
	for len(s) < 1200 {
		s += "<!-- pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad pad -->"
	}
	return s
}

// TestSearchTitles 五站并发搜 + 去重：对着本地 httptest 服务器，
// 验证 SearchTitles 能把五站的结果合并、同名去重（Source 拼多站）、
// 按站点数排序；单个站点失败不影响其他站。
func TestSearchTitles(t *testing.T) {
	hg := padSearchFixture(`<html><body><div class="hg-search-results"><div class="hg-card-grid">
<div class="hg-drama-card" data-track-title="秘密教学"><div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/123/">秘密教学</a></div></div></div>
<div class="hg-drama-card" data-track-title="秘密教学（新）"><div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/124/">秘密教学（新）</a></div></div></div>
</div></div></body></html>`)
	ht := padSearchFixture(`<html><body>
<article class="drama-card"><div class="card-info"><div><a href="/drama/2232/"><h3>秘密教学</h3></a></div></div></article>
<article class="drama-card"><div class="card-info"><div><a href="/drama/2233/"><h3>秘密教学背后的家庭成长</h3></a></div></div></article>
</body></html>`)
	hg2 := padSearchFixture(`<html><body><main>
<div class="sr-b"><h2><a href="/detail/3237/">秘密教学</a></h2></div>
<div class="sr-b"><h2><a href="/detail/2481/">子豪的秘密教学</a></h2></div>
</main></body></html>`)
	enc, err := yeguoEncryptForTest([]byte(`{"data":{"keyword":"秘密教学","total":3,"list":[{"id":3122,"title":"秘密教学"},{"id":3422,"title":"秘密教学（黄瓜版）"},{"id":3453,"title":"子豪的秘密教学"}]}}`))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch {
		case r.URL.Path == "/api.php/api/search/result":
			w.Header().Set("Content-Type", "application/json")
			fmt.Fprintf(w, `{"errcode":0,"timestamp":1795768240,"data":%q}`, enc)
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
	rs := New(nil, t.TempDir(), 12*time.Hour, 5*time.Second, nil)
	for _, k := range []string{"yeguo", "dj51", "huangguoai", "huangtao", "huangguo"} {
		rs.SetSearchBaseURL(k, ts.URL)
	}
	got := rs.SearchTitles(context.Background(), "秘密教学")
	if len(got) == 0 {
		t.Fatal("SearchTitles 应返回候选")
	}
	// 「秘密教学」五站都有，应排第一且 Source 拼了多站。
	if got[0].Title != "秘密教学" {
		t.Fatalf("第一条 = %q, want 秘密教学（五站都有）", got[0].Title)
	}
	if n := len(strings.Split(got[0].Source, ",")); n < 4 {
		t.Fatalf("秘密教学应来自 ≥4 站，得到 %d 站：%s", n, got[0].Source)
	}
	// 去重：同名只留一条。
	seen := map[string]bool{}
	for _, c := range got {
		if seen[c.Title] {
			t.Fatalf("同名候选重复：%q", c.Title)
		}
		seen[c.Title] = true
	}
	// 空查询不搜。
	if got := rs.SearchTitles(context.Background(), "  "); got != nil {
		t.Fatalf("空查询应返回 nil，得到 %+v", got)
	}
}

// TestSearchTitlesSiteFailure 单个站点失败不影响其他站：
// 把黄桃指到一个 404 的服务器，秘密教学仍应从其余站搜到。
func TestSearchTitlesSiteFailure(t *testing.T) {
	good := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, padSearchFixture(`<html><body><div class="hg-search-results"><div class="hg-card-grid">
<div class="hg-drama-card" data-track-title="秘密教学"><div class="hg-drama-card__body"><div class="hg-drama-card__title"><a href="/video/123/">秘密教学</a></div></div></div>
</div></div></body></html>`))
	}))
	defer good.Close()
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.NotFound(w, r)
	}))
	defer bad.Close()
	rs := New(nil, t.TempDir(), 12*time.Hour, 5*time.Second, nil)
	rs.SetSearchBaseURL("dj51", good.URL)
	rs.SetSearchBaseURL("huangguoai", good.URL)
	rs.SetSearchBaseURL("huangtao", bad.URL)
	rs.SetSearchBaseURL("huangguo", bad.URL)
	rs.SetSearchBaseURL("yeguo", bad.URL)
	got := rs.SearchTitles(context.Background(), "秘密教学")
	if len(got) != 1 || got[0].Title != "秘密教学" {
		t.Fatalf("应只从好站拿到 秘密教学，得到 %+v", got)
	}
}

// TestYeguoDecryptErrors 解密的错误路径：非法 base64、长度不对、填充不对
// 都应返回错误，不崩。
func TestYeguoDecryptErrors(t *testing.T) {
	if _, err := yeguoDecrypt("!!!not-base64!!!"); err == nil {
		t.Fatal("非法 base64 应报错")
	}
	if _, err := yeguoDecrypt(base64.StdEncoding.EncodeToString([]byte("short"))); err == nil {
		t.Fatal("长度不是 16 倍数应报错")
	}
	// 用正确密钥加密但改掉最后一个字节（填充被破坏）。
	enc, err := yeguoEncryptForTest([]byte(`{"a":1}`))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	raw, _ := base64.StdEncoding.DecodeString(enc)
	raw[len(raw)-1] ^= 0xff
	bad := base64.StdEncoding.EncodeToString(raw)
	if _, err := yeguoDecrypt(bad); err == nil {
		t.Fatal("填充被破坏应报错")
	}
}

// TestSearchYeguoErrors 野果搜索的错误路径：非 200、errcode 非 0、
// 解不开的 data，都应返回空候选，不崩。
func TestSearchYeguoErrors(t *testing.T) {
	// 固定 500 的站。
	bad := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer bad.Close()
	if got := searchYeguo(context.Background(), bad.Client(), bad.URL, "秘密教学"); len(got) != 0 {
		t.Fatalf("500 应返回空候选，得到 %+v", got)
	}
	// errcode 非 0。
	errcode := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"errcode":1,"data":""}`)
	}))
	defer errcode.Close()
	if got := searchYeguo(context.Background(), errcode.Client(), errcode.URL, "秘密教学"); len(got) != 0 {
		t.Fatalf("errcode=1 应返回空候选，得到 %+v", got)
	}
	// 解不开的 data。
	badcrypt := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		fmt.Fprint(w, `{"errcode":0,"data":"!!!not-base64!!!"}`)
	}))
	defer badcrypt.Close()
	if got := searchYeguo(context.Background(), badcrypt.Client(), badcrypt.URL, "秘密教学"); len(got) != 0 {
		t.Fatalf("解不开的 data 应返回空候选，得到 %+v", got)
	}
}

// ---------- 野果搜索（加密 API） ----------

// TestYeguoDecryptReal 用真实接口返回的密文验证 key/iv/mode 与线上一致：
// testdata/yeguo_search_siling.json 是搜「死灵法师」的真实响应（total 0），
// 解密后应得到 keyword 与 total。
func TestYeguoDecryptReal(t *testing.T) {
	raw, err := os.ReadFile("testdata/yeguo_search_siling.json")
	if err != nil {
		t.Fatalf("读 fixture: %v", err)
	}
	var env struct {
		ErrCode int    `json:"errcode"`
		Data    string `json:"data"`
	}
	if err := json.Unmarshal(raw, &env); err != nil || env.ErrCode != 0 {
		t.Fatalf("fixture 不对：errcode=%d err=%v", env.ErrCode, err)
	}
	plain, err := yeguoDecrypt(env.Data)
	if err != nil {
		t.Fatalf("yeguoDecrypt: %v", err)
	}
	var payload struct {
		Data struct {
			Keyword string `json:"keyword"`
			Total   int    `json:"total"`
			List    []struct {
				Title string `json:"title"`
			} `json:"list"`
		} `json:"data"`
	}
	if err := json.Unmarshal(plain, &payload); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}
	if payload.Data.Keyword != "死灵法师" || payload.Data.Total != 0 || len(payload.Data.List) != 0 {
		t.Fatalf("解密结果不对：%+v", payload.Data)
	}
}

// yeguoEncryptForTest 仅供测试：用同一套参数加密，验证 yeguoDecrypt 能 round-trip。
func yeguoEncryptForTest(plain []byte) (string, error) {
	block, err := aes.NewCipher([]byte(yeguoCryptKey))
	if err != nil {
		return "", err
	}
	pad := aes.BlockSize - len(plain)%aes.BlockSize
	padded := append(append([]byte{}, plain...), bytes.Repeat([]byte{byte(pad)}, pad)...)
	out := make([]byte, len(padded))
	cipher.NewCBCEncrypter(block, []byte(yeguoCryptIV)).CryptBlocks(out, padded)
	return base64.StdEncoding.EncodeToString(out), nil
}

func TestYeguoDecryptRoundTrip(t *testing.T) {
	want := `{"data":{"keyword":"秘密教学","total":3,"list":[{"id":3122,"title":"秘密教学"}]}}`
	enc, err := yeguoEncryptForTest([]byte(want))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	plain, err := yeguoDecrypt(enc)
	if err != nil {
		t.Fatalf("decrypt: %v", err)
	}
	if string(plain) != want {
		t.Fatalf("round-trip 不一致：%s", plain)
	}
}

// TestSearchYeguo 对着本地 httptest 服务器：返回一段用同一套参数加密的
// 搜索结果，验证整条 POST + 解密 + 解析链路。
func TestSearchYeguo(t *testing.T) {
	plain := `{"data":{"keyword":"秘密教学","total":3,"page":1,"has_more":false,"list":[{"id":3122,"title":"秘密教学"},{"id":3422,"title":"秘密教学（黄瓜版）"},{"id":3453,"title":"子豪的秘密教学"}]}}`
	enc, err := yeguoEncryptForTest([]byte(plain))
	if err != nil {
		t.Fatalf("encrypt: %v", err)
	}
	ts := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api.php/api/search/result" {
			http.NotFound(w, r)
			return
		}
		if r.Method != http.MethodPost {
			t.Errorf("method = %s, want POST", r.Method)
		}
		if err := r.ParseForm(); err != nil {
			t.Errorf("parse form: %v", err)
		}
		if r.Form.Get("keyword") != "秘密教学" {
			t.Errorf("keyword = %q, want 秘密教学", r.Form.Get("keyword"))
		}
		w.Header().Set("Content-Type", "application/json")
		fmt.Fprintf(w, `{"errcode":0,"timestamp":1795768240,"data":%q}`, enc)
	}))
	defer ts.Close()
	got := searchYeguo(context.Background(), ts.Client(), ts.URL, "秘密教学")
	if len(got) != 3 {
		t.Fatalf("应解析到 3 条，得到 %d: %+v", len(got), got)
	}
	if got[0].Title != "秘密教学" || !strings.Contains(got[0].URL, "/drama/detail/3122/") {
		t.Fatalf("第一条不对: %+v", got[0])
	}
	if got[1].Title != "秘密教学（黄瓜版）" {
		t.Fatalf("第二条不对: %+v", got[1])
	}
}
