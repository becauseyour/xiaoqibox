package web

import (
	"html/template"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/config"
	"github.com/becauseyour/xiaoqibox/internal/live"
	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// newTemplateServer 加载真实模板目录。模板语法错误只在加载时才暴露，
// 而生产环境是启动即 Fail，所以测试里至少要跑一遍加载。
func newTemplateServer(t *testing.T) *Server {
	t.Helper()
	dir := t.TempDir()
	st, err := store.Open(dir)
	if err != nil {
		t.Fatalf("打开测试库失败: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if err := st.Migrate(); err != nil {
		t.Fatalf("迁移失败: %v", err)
	}
	s := &Server{
		cfg:        &config.Config{SiteName: "小七影视"},
		st:         st,
		auth:       nil,
		vods:       vod.NewAggregator(),
		pages:      map[string]*template.Template{},
		fsys:       os.DirFS("../../web"),
		loginGuard: &guard{fails: map[string]*failInfo{}},
		result:     newResultCache(),
		detail:     newDetailCache(),
	}
	if err := s.loadTemplates(); err != nil {
		t.Fatalf("加载模板失败: %v", err)
	}
	return s
}

// 所有页面模板都要能解析。新增模板时忘了函数或写错动作，这里会先红。
func TestAllTemplatesLoad(t *testing.T) {
	s := newTemplateServer(t)
	want := len(pageList) + len(adminPageList)
	if len(s.pages) != want {
		t.Fatalf("应加载 %d 个模板，实际 %d", want, len(s.pages))
	}
}

// 后台总览要能真的渲染出来，尤其是健康度表格。
func TestRenderAdminDashboardWithHealth(t *testing.T) {
	s := newTemplateServer(t)
	now := time.Now()

	// 灌一些统计，覆盖「正常 / 预警 / 无数据」三种显示。
	a := s.vods
	_ = now
	for i := 0; i < 10; i++ {
		a.SeedHealthForTest("好站", true, nil)
	}
	a.SeedHealthForTest("差站", true, nil)
	a.SeedHealthForTest("差站", false, errString("502 Bad Gateway"))
	a.SeedHealthForTest("中等站", true, nil)
	a.SeedHealthForTest("中等站", false, errString("timeout"))
	a.SeedHealthForTest("中等站", true, nil)
	a.SeedHealthForTest("中等站", false, errString("timeout"))

	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	c := &Ctx{W: rec, R: req, User: &store.User{
		ID: 1, Username: "admin", Role: store.RoleAdmin, Status: store.StatusActive,
	}}

	data := map[string]any{
		"UserCount": 0, "ActiveCount": 0, "BannedCount": 0, "AdminCount": 1,
		"InviteCount": 0, "UsableInvite": 0, "SiteCount": 0,
		"SiteHealth":    a.HealthSnapshot(),
		"Unhealthy":     1,
		"SchemaVersion": 1,
		// Stats 必须给：模板访问了 .Stats.LastMode，nil 会让整页渲染中断。
		"Stats": live.Stats{},
	}
	s.render(c, "admin_dashboard", data)

	if rec.Code != http.StatusOK {
		t.Fatalf("渲染应 200，得到 %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{"影视源健康度", "好站", "差站", "中等站", "502 Bad Gateway"} {
		if !strings.Contains(body, want) {
			t.Fatalf("总览页缺少 %q", want)
		}
	}
	if !strings.Contains(body, "1 个异常") {
		t.Fatal("应提示异常站点数量")
	}
}

// 没有任何数据时也不该崩，且要给出说明文案。
func TestRenderAdminDashboardWithoutHealth(t *testing.T) {
	s := newTemplateServer(t)
	rec := httptest.NewRecorder()
	req := httptest.NewRequest(http.MethodGet, "/admin", nil)
	c := &Ctx{W: rec, R: req, User: &store.User{ID: 1, Username: "admin", Role: store.RoleAdmin}}

	s.render(c, "admin_dashboard", map[string]any{
		"UserCount": 0, "ActiveCount": 0, "BannedCount": 0, "AdminCount": 1,
		"InviteCount": 0, "UsableInvite": 0, "SiteCount": 0,
		"Stats":      live.Stats{},
		"SiteHealth": []vod.Health{}, "Unhealthy": 0, "SchemaVersion": 1,
	})
	if rec.Code != http.StatusOK {
		t.Fatalf("渲染应 200，得到 %d", rec.Code)
	}
	if !strings.Contains(rec.Body.String(), "还没有请求过任何影视源") {
		t.Fatal("无数据时应给出说明文案")
	}
}

// errString 把字符串变成 error，省去到处 errors.New。
type errString string

func (e errString) Error() string { return string(e) }
