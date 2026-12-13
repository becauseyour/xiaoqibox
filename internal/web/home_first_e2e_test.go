package web

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/becauseyour/xiaoqibox/internal/store"
)

// 端到端验证「固定首页源」真的体现在订阅配置里。
//
// putHomeFirst 本身有单元测试，但那只证明切片顺序变了。真正决定用户看到
// 什么的是 /tvbox/config.json 输出的 sites 数组顺序——TVBox 系客户端加载
// 配置后默认展示第一个源，排错了首页就是别的站。这条测试从建站点、建订阅
// 一路走到 HTTP 响应，确保中间没有别的环节把顺序改回去。
func TestTVBoxConfigHomeSiteFirst(t *testing.T) {
	env := newTestEnv(t, nil)

	for _, n := range []string{"甲站", "乙站", "丙站"} {
		if err := env.st.SaveSite(&store.Site{
			Name: n, API: "https://" + n + ".example/api", Enabled: true,
		}); err != nil {
			t.Fatalf("创建站点 %s 失败: %v", n, err)
		}
	}

	u := newUser(t, env, "subowner", "pw123456", store.RoleUser)
	sub := &store.Subscription{
		Name:     "客厅",
		Slug:     "living",
		Sites:    "甲站,乙站,丙站",
		HomeSite: "丙站", // 把最后一个设为首页
		Enabled:  true,
		OwnerID:  u.ID,
	}
	if err := env.st.SaveSubscription(sub); err != nil {
		t.Fatalf("创建订阅失败: %v", err)
	}
	// 保存时 cleanHomeSite 会校验，确认它没有把丙站清成空。
	if sub.HomeSite != "丙站" {
		t.Fatalf("首页源应保留，得到 %q", sub.HomeSite)
	}

	// 带 token 访问该订阅的配置。
	token := env.srv.playlistToken(u.ID)
	r := httptest.NewRequest(http.MethodGet, "/sub/living.json?token="+token, nil)
	r.Host = "tv.example.com"
	r.RemoteAddr = "127.0.0.1:1"
	w := httptest.NewRecorder()
	env.srv.Handler().ServeHTTP(w, r)

	if w.Code != http.StatusOK {
		t.Fatalf("订阅配置应 200，得到 %d（body=%s）", w.Code, w.Body.String())
	}

	var cfg struct {
		Sites []struct {
			Key  string `json:"key"`
			Name string `json:"name"`
			API  string `json:"api"`
		} `json:"sites"`
	}
	if err := json.Unmarshal(w.Body.Bytes(), &cfg); err != nil {
		t.Fatalf("配置不是合法 JSON: %v\n%s", err, w.Body.String())
	}
	if len(cfg.Sites) != 3 {
		t.Fatalf("应输出 3 个源，得到 %d", len(cfg.Sites))
	}
	if cfg.Sites[0].Name != "丙站" {
		names := make([]string, len(cfg.Sites))
		for i, s := range cfg.Sites {
			names[i] = s.Name
		}
		t.Fatalf("首页源应排第一，实际顺序 %v", names)
	}
	// 其余两站顺序应保持原样（甲、乙），不能被 append 搞乱。
	if cfg.Sites[1].Name != "甲站" || cfg.Sites[2].Name != "乙站" {
		t.Fatalf("其余站点顺序应为 甲、乙，得到 %s、%s", cfg.Sites[1].Name, cfg.Sites[2].Name)
	}
}
