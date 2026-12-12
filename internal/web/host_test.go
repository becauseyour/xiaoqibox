package web

import (
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/config"
)

var _ = strings.Contains

func newTestServer() *Server { return &Server{cfg: &config.Config{}} }

func TestObserveHostPublicMapping(t *testing.T) {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://139.224.57.86:65333/me", nil)
	r.Host = "139.224.57.86:65333"
	s.observeHost(r)
	if got := s.PublicBase(); got != "http://139.224.57.86:65333" {
		t.Fatalf("端口映射未校准: %s", got)
	}
}

func TestObserveHostBehindProxy(t *testing.T) {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://10.0.0.5:7812/me", nil)
	r.Host = "10.0.0.5:7812"
	r.Header.Set("X-Forwarded-Host", "tv.example.com")
	r.Header.Set("X-Forwarded-Proto", "https")
	s.observeHost(r)
	if got := s.PublicBase(); got != "https://tv.example.com" {
		t.Fatalf("反代地址未校准: %s", got)
	}
}

func TestObserveHostSkipsLocal(t *testing.T) {
	s := newTestServer()
	r := httptest.NewRequest("GET", "http://localhost:7812/me", nil)
	r.Host = "localhost:7812"
	s.observeHost(r)
	if got := s.PublicBase(); strings.Contains(got, "localhost") || strings.Contains(got, "127.0.0.1") {
		t.Fatalf("本机地址不应被采纳: %s", got)
	}
}

func TestPublicBaseManualWins(t *testing.T) {
	s := &Server{cfg: &config.Config{PublicBase: "https://fixed.example.com"}}
	r := httptest.NewRequest("GET", "http://139.224.57.86:65333/me", nil)
	r.Host = "139.224.57.86:65333"
	s.observeHost(r)
	if got := s.PublicBase(); got != "https://fixed.example.com" {
		t.Fatalf("手动配置应优先: %s", got)
	}
}
