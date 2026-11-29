package web

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"tgdrama/internal/tgclient"
)

func writeJSON(w http.ResponseWriter, code int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(v)
}

func writeError(w http.ResponseWriter, code int, msg string) {
	writeJSON(w, code, map[string]string{"error": msg})
}

// writeJSONETag 带 ETag 的 JSON 响应：浏览器二次打开同一页时携带 If-None-Match，
// 媒体库没变化就直接 304（零响应体），省掉整包 JSON 传输与解析。
func writeJSONETag(w http.ResponseWriter, r *http.Request, etag string, v any) {
	w.Header().Set("ETag", etag)
	w.Header().Set("Cache-Control", "private, max-age=0, must-revalidate")
	if etagMatches(r.Header.Get("If-None-Match"), etag) {
		w.WriteHeader(http.StatusNotModified)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

// etagMatches 按 RFC 9110 比较 If-None-Match：支持多值列表、
// 弱验证器 W/"..."、以及 "*"；不再用子串匹配——旧实现里
// `strings.Contains(inm, etag)` 会把 "v1-12" 误判成 "v1-1" 的命中，
// 也接受未加引号的非法 ETag。
func etagMatches(inm, etag string) bool {
	if inm == "" || etag == "" {
		return false
	}
	want := normalizeETag(etag)
	if want == "" {
		return false
	}
	for _, part := range strings.Split(inm, ",") {
		part = strings.TrimSpace(part)
		if part == "*" {
			return true
		}
		if normalizeETag(part) == want {
			return true
		}
	}
	return false
}

// normalizeETag 去掉弱验证器前缀与引号，只留裸值用于比较。
func normalizeETag(s string) string {
	s = strings.TrimSpace(s)
	s = strings.TrimPrefix(s, "W/")
	s = strings.Trim(s, `"`)
	return strings.TrimSpace(s)
}

func boolInt(b bool) int {
	if b {
		return 1
	}
	return 0
}

func quoteETag(s string) string {
	// RFC 9110：ETag 必须是带引号的字符串。旧实现是恒等函数，
	// 发出去的是裸 `ETag: v1-…`，代理/浏览器可能忽略或误处理。
	return `"` + s + `"`
}

func parsePathID(r *http.Request, key string) (int64, error) {
	return strconv.ParseInt(r.PathValue(key), 10, 64)
}

// decodeJSONBody 带 64KB 上限的 JSON 请求体解析：本服务无鉴权、
// 可能暴露在局域网，裸 json.NewDecoder(r.Body) 会无上限读请求体。
// 排行榜规则接口已有自己的 MaxBytesReader（256KB/64KB），不在此列。
func decodeJSONBody(w http.ResponseWriter, r *http.Request, v any) error {
	return json.NewDecoder(http.MaxBytesReader(w, r.Body, 64<<10)).Decode(v)
}

// ---- 鉴权 ----

func (s *Server) handleAuthStatus(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"authorized": s.svc.IsAuthorized(),
		"phase":      s.svc.AuthPhase(),
		"message":    s.svc.AuthMessage(),
		"mode":       s.svc.LoginMode(),
	})
}

// handleAuthMode 切换登录方式：PC 端默认扫码，移动端默认账号（手机号 + 验证码）。
// 前端按设备算好偏好后调这里，后端据此决定生成二维码还是等手机号。
func (s *Server) handleAuthMode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Mode string `json:"mode"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.svc.SetLoginMode(body.Mode); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"mode": s.svc.LoginMode()})
}

// handleSubmitPhone 账号登录第一步：提交手机号，Telegram 会发验证码
func (s *Server) handleSubmitPhone(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Phone string `json:"phone"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.svc.SubmitPhone(body.Phone); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleSubmitCode 账号登录第二步：提交验证码
func (s *Server) handleSubmitCode(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Code string `json:"code"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if err := s.svc.SubmitCode(body.Code); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

func (s *Server) handleQR(w http.ResponseWriter, r *http.Request) {
	if s.svc.LoginMode() == tgclient.ModePhone {
		writeError(w, http.StatusNotFound, "当前是账号登录，请用手机号登录")
		return
	}
	loginURL, expires, ok := s.svc.QRInfo()
	if !ok {
		msg := "二维码生成中，正在连接 Telegram…"
		if m := s.svc.AuthMessage(); m != "" {
			msg = m
		}
		writeError(w, http.StatusNotFound, msg)
		return
	}
	// 二维码 token 只有 30 秒有效期：剩不到 8 秒就别再交给前端了，
	// 否则用户扫到的是一张必然报 AUTH_TOKEN_EXPIRED 的过期码。
	if !expires.After(time.Now().Add(8 * time.Second)) {
		writeError(w, http.StatusNotFound, "二维码即将过期，正在刷新…")
		return
	}
	// expires 是 unix 秒：前端据此在过期前主动换码，而不是按固定间隔轮询
	resp := map[string]any{"url": loginURL, "expires": expires.Unix()}
	// PNG 以 data URL 内联返回：部分广告拦截扩展按 qr.png 这类路径模式
	// 拦截二维码图片请求，内联数据不触发图片过滤。
	if pngData, err := s.svc.QrImage(r.Context()); err == nil && len(pngData) > 0 {
		resp["img"] = "data:image/png;base64," + base64.StdEncoding.EncodeToString(pngData)
	}
	w.Header().Set("Cache-Control", "no-store")
	writeJSON(w, http.StatusOK, resp)
}

func (s *Server) handleQRImage(w http.ResponseWriter, r *http.Request) {
	pngData, err := s.svc.QrImage(r.Context())
	if err != nil {
		if errors.Is(err, tgclient.ErrQRNotReady) {
			// 用 503 而不是 404：<img> 出错后前端会按 Retry-After 继续重试
			w.Header().Set("Retry-After", "2")
			writeError(w, http.StatusServiceUnavailable, "二维码生成中，请稍候")
			return
		}
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	w.Header().Set("Content-Type", "image/png")
	w.Header().Set("Cache-Control", "no-cache")
	_, _ = w.Write(pngData)
}

func (s *Server) handleSubmitPassword(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Password string `json:"password"`
	}
	if err := decodeJSONBody(w, r, &body); err != nil {
		writeError(w, http.StatusBadRequest, "请求格式错误")
		return
	}
	if body.Password == "" {
		writeError(w, http.StatusBadRequest, "密码不能为空")
		return
	}
	if err := s.svc.SubmitPassword(body.Password); err != nil {
		writeError(w, http.StatusBadRequest, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}

// handleAuthLogout 退出登录：注销授权并清除本地会话，随后客户端以未登录状态重连
func (s *Server) handleAuthLogout(w http.ResponseWriter, r *http.Request) {
	if err := s.svc.Logout(r.Context()); err != nil {
		writeError(w, http.StatusInternalServerError, err.Error())
		return
	}
	writeJSON(w, http.StatusOK, map[string]bool{"ok": true})
}
