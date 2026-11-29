package main

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestStartingHandler(t *testing.T) {
	h := startingHandler()

	// 首页返回 200 的正在启动页
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("首页状态码 = %d，想要 200", rec.Code)
	}
	body, _ := io.ReadAll(rec.Result().Body)
	if !strings.Contains(string(body), "正在启动") {
		t.Fatalf("首页没有正在启动提示: %s", body)
	}

	// 接口在启动期间返回 503
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/api/shows", nil))
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("接口状态码 = %d，想要 503", rec.Code)
	}
}

func TestSwitchableHandler(t *testing.T) {
	s := newSwitchableHandler(startingHandler())

	rec := httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("切换前状态码 = %d，想要 200", rec.Code)
	}

	full := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusTeapot)
	})
	s.Set(full)
	rec = httptest.NewRecorder()
	s.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusTeapot {
		t.Fatalf("切换后状态码 = %d，想要 418", rec.Code)
	}
}
