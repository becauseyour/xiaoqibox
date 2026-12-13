package store

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

// 归属地接口慢的时候，登录不能被它拖住：先落库，再异步补写。
func TestAddLoginLogDoesNotBlockOnGeoLookup(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		time.Sleep(800 * time.Millisecond)
		_, _ = w.Write([]byte(`{"status":"success","country":"中国","city":"杭州"}`))
	}))
	defer srv.Close()
	t.Setenv("XQ_IPGEO_URL", srv.URL+"/{ip}")

	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer st.Close()

	start := time.Now()
	if err := st.AddLoginLog(0, "alice", "9.9.9.9", "ua", true); err != nil {
		t.Fatalf("写日志失败: %v", err)
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("AddLoginLog 被归属地查询拖住了: %v", d)
	}

	readLoc := func() string {
		var loc string
		err := st.DB().QueryRow(`SELECT location FROM login_logs ORDER BY id DESC LIMIT 1`).Scan(&loc)
		if err != nil {
			t.Fatalf("读日志失败: %v", err)
		}
		return loc
	}
	if loc := readLoc(); loc != "" {
		t.Fatalf("公网地址初始应为空，实际 %q", loc)
	}

	deadline := time.Now().Add(4 * time.Second)
	for time.Now().Before(deadline) {
		if readLoc() != "" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatal("异步归属地没有补写回来")
}

// 内网地址本地就能判定，直接写进日志，不用等异步。
func TestAddLoginLogLocalIPFilledImmediately(t *testing.T) {
	st, err := Open(t.TempDir())
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	defer st.Close()

	if err := st.AddLoginLog(0, "bob", "192.168.1.7", "ua", true); err != nil {
		t.Fatalf("写日志失败: %v", err)
	}
	var loc string
	if err := st.DB().QueryRow(`SELECT location FROM login_logs ORDER BY id DESC LIMIT 1`).Scan(&loc); err != nil {
		t.Fatalf("读日志失败: %v", err)
	}
	if loc != "内网" {
		t.Fatalf("内网地址应立即写入归属地，实际 %q", loc)
	}
}
