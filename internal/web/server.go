package web

import (
	"bytes"
	"compress/gzip"
	"embed"
	"fmt"
	"html/template"
	"io/fs"
	"net"
	"net/http"
	"runtime/debug"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/config"
	"github.com/becauseyour/xiaoqibox/internal/epg"
	"github.com/becauseyour/xiaoqibox/internal/live"
	"github.com/becauseyour/xiaoqibox/internal/logx"
	"github.com/becauseyour/xiaoqibox/internal/metrics"
	"github.com/becauseyour/xiaoqibox/internal/spider"
	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/vod"
)

// Server HTTP 服务。
type Server struct {
	cfg      *config.Config
	st       *store.Store
	auth     *auth.Manager
	vods     *vod.Aggregator
	live     *live.Manager
	spiderRT *spider.Runtime
	epgCli   *epg.Client
	pages    map[string]*template.Template
	fsys     fs.FS
	static   http.Handler

	baseIP   string
	baseOnce sync.Once

	// 对外地址自动校准：用户用 http://公网IP:映射端口 打开页面时，
	// 从 Host 头学到真实端口，避免生成 7812 这种容器内端口的订阅地址。
	observedMu   sync.RWMutex
	observedBase string

	loginGuard *guard
	result     *resultCache
	livePage   livePageCache
	detail     *detailCache

	// 按客户端 IP 限流。上游敏感接口额度紧，订阅类接口额度宽。
	rlUpstream *limiter
	rlSub      *limiter
}

// New 创建服务。
func New(cfg *config.Config, st *store.Store, am *auth.Manager, lm *live.Manager, assets embed.FS) (*Server, error) {
	sub, err := fs.Sub(assets, "web")
	if err != nil {
		return nil, err
	}
	staticFS, err := fs.Sub(sub, "static")
	if err != nil {
		return nil, err
	}
	rt := spider.NewRuntime(spider.Config{
		Dir:       cfg.SpiderDir(),
		NodeBin:   cfg.SpiderNodeBin(),
		PyBin:     cfg.SpiderPythonBin(),
		DockerBin: cfg.SpiderDockerBin(),
		Image:     cfg.SpiderImageRef(),
	})
	s := &Server{
		cfg:      cfg,
		spiderRT: rt,
		st:       st,
		auth:     am,
		vods:     vod.NewAggregator(),
		live:     lm,
		epgCli:   epg.New(),
		fsys:     sub,
		static:   http.StripPrefix("/static/", http.FileServer(http.FS(staticFS))),
		pages:    map[string]*template.Template{},
		loginGuard: &guard{
			fails: map[string]*failInfo{},
		},
		result: newResultCache(),
		detail: newDetailCache(),
	}
	if cfg.RateLimit > 0 {
		// 订阅类接口的额度给到 4 倍：播放器会周期性刷新列表，一次订阅
		// 可能带十几个频道组的请求，按上游接口的额度会误伤正常用户。
		s.rlUpstream = newLimiter(cfg.RateLimit, cfg.RateLimit/4)
		s.rlSub = newLimiter(cfg.RateLimit*4, cfg.RateLimit)
	}
	if lm != nil {
		// 直播频道数是判断「数据同步是否偷偷失败」最快的信号：
		// 掉到 0 往往说明所有源都拉不到，但页面看起来一切正常。
		metrics.RegisterGauge("xq_live_channels", "当前直播频道数", func() float64 {
			return float64(lm.Stats().Channels)
		})
	}
	if err := s.loadTemplates(); err != nil {
		return nil, err
	}
	return s, nil
}

var pageList = []string{
	"login", "register", "home", "search", "detail", "play", "live", "me", "error",
}

var adminPageList = []string{
	"admin_dashboard", "admin_users", "admin_invites", "admin_sites",
	"admin_spiders", "admin_spider_edit",
	"admin_subs", "admin_live", "admin_settings", "admin_logs",
}

func (s *Server) loadTemplates() error {
	funcs := templateFuncs()
	for _, p := range pageList {
		t, err := template.New("base").Funcs(funcs).ParseFS(s.fsys,
			"templates/base.html", "templates/"+p+".html")
		if err != nil {
			return fmt.Errorf("加载模板 %s 失败: %w", p, err)
		}
		s.pages[p] = t
	}
	for _, p := range adminPageList {
		t, err := template.New("base").Funcs(funcs).ParseFS(s.fsys,
			"templates/admin_base.html", "templates/"+p+".html")
		if err != nil {
			return fmt.Errorf("加载模板 %s 失败: %w", p, err)
		}
		s.pages[p] = t
	}
	return nil
}

// ---------- 路由 ----------

type handler func(*Ctx)

// Ctx 请求上下文。
type Ctx struct {
	W      http.ResponseWriter
	R      *http.Request
	User   *store.User
	params map[string]string
}

// Query 取查询参数。
func (c *Ctx) Query(k string) string { return c.R.URL.Query().Get(k) }

// Form 取表单值。
func (c *Ctx) Form(k string) string { return strings.TrimSpace(c.R.FormValue(k)) }

// IP 客户端 IP。
func (c *Ctx) IP() string {
	if v := c.R.Header.Get("X-Forwarded-For"); v != "" {
		if i := strings.IndexByte(v, ','); i > 0 {
			return strings.TrimSpace(v[:i])
		}
		return strings.TrimSpace(v)
	}
	if v := c.R.Header.Get("X-Real-IP"); v != "" {
		return v
	}
	host, _, err := net.SplitHostPort(c.R.RemoteAddr)
	if err != nil {
		return c.R.RemoteAddr
	}
	return host
}

type route struct {
	method  string
	pattern string
	prefix  bool
	h       handler
	auth    bool // 需要登录
	admin   bool // 需要管理员
}

// Handler 构建 http.Handler。
func (s *Server) Handler() http.Handler {
	routes := []route{
		// 公开
		{method: "GET", pattern: "/login", h: s.handleLoginPage},
		{method: "POST", pattern: "/login", h: s.handleLoginPost},
		{method: "GET", pattern: "/register", h: s.handleRegisterPage},
		{method: "POST", pattern: "/register", h: s.handleRegisterPost},
		{method: "GET", pattern: "/logout", h: s.handleLogout},
		{method: "GET", pattern: "/health", h: s.handleHealth},
		{method: "GET", pattern: "/metrics", h: s.handleMetrics},
		{method: "GET", pattern: "/static/", prefix: true, h: s.handleStatic},

		// 播放列表：给 OK影视/TiviMate 订阅用，带 token 校验
		{method: "GET", pattern: "/playlist.m3u", h: s.handlePlaylist},
		{method: "GET", pattern: "/tvbox/config.json", h: s.handleTVBoxConfig},
		{method: "GET", pattern: "/tvbox/api", h: s.handleTVBoxAPI},
		// 订阅方案：/sub/{slug}.json 给 TVBox、/sub/{slug}.m3u 给播放器
		{method: "GET", pattern: "/sub/", prefix: true, h: s.handleSubEntry},
		// 单个直播源：/live/{id}.m3u
		{method: "GET", pattern: "/live/", prefix: true, h: s.handleLiveSourceM3U},
		// 节目单（XMLTV）：/epg/{id}.xml 与合并版 /epg/all.xml
		{method: "GET", pattern: "/epg/", prefix: true, h: s.handleEPG},

		// 用户端
		{method: "GET", pattern: "/", h: s.handleHome, auth: true},
		{method: "GET", pattern: "/search", h: s.handleSearch, auth: true},
		{method: "GET", pattern: "/category", h: s.handleCategory, auth: true},
		{method: "GET", pattern: "/detail", h: s.handleDetail, auth: true},
		{method: "GET", pattern: "/play", h: s.handlePlay, auth: true},
		{method: "GET", pattern: "/live", h: s.handleLive, auth: true},
		{method: "GET", pattern: "/me", h: s.handleMe, auth: true},
		{method: "POST", pattern: "/api/favorite", h: s.handleFavorite, auth: true},
		{method: "POST", pattern: "/api/history", h: s.handleSaveHistory, auth: true},
		{method: "GET", pattern: "/api/resolve", h: s.handleResolve, auth: true},
		{method: "GET", pattern: "/api/live/groups", h: s.handleLiveGroups, auth: true},
		{method: "POST", pattern: "/me/password", h: s.handleChangePassword, auth: true},
		{method: "POST", pattern: "/me/subs/save", h: s.handleMeSubSave, auth: true},
		{method: "POST", pattern: "/me/subs/delete", h: s.handleMeSubDelete, auth: true},

		// 管理端
		{method: "GET", pattern: "/admin", h: s.handleAdminDashboard, auth: true, admin: true},
		{method: "GET", pattern: "/admin/users", h: s.handleAdminUsers, auth: true, admin: true},
		{method: "POST", pattern: "/admin/users/status", h: s.handleAdminUserStatus, auth: true, admin: true},
		{method: "POST", pattern: "/admin/users/role", h: s.handleAdminUserRole, auth: true, admin: true},
		{method: "POST", pattern: "/admin/users/delete", h: s.handleAdminUserDelete, auth: true, admin: true},
		{method: "POST", pattern: "/admin/users/password", h: s.handleAdminUserPassword, auth: true, admin: true},
		{method: "GET", pattern: "/admin/invites", h: s.handleAdminInvites, auth: true, admin: true},
		{method: "POST", pattern: "/admin/invites/create", h: s.handleAdminInviteCreate, auth: true, admin: true},
		{method: "POST", pattern: "/admin/invites/toggle", h: s.handleAdminInviteToggle, auth: true, admin: true},
		{method: "POST", pattern: "/admin/invites/delete", h: s.handleAdminInviteDelete, auth: true, admin: true},
		{method: "GET", pattern: "/admin/sites", h: s.handleAdminSites, auth: true, admin: true},
		{method: "POST", pattern: "/admin/sites/save", h: s.handleAdminSiteSave, auth: true, admin: true},
		{method: "POST", pattern: "/admin/sites/delete", h: s.handleAdminSiteDelete, auth: true, admin: true},
		{method: "POST", pattern: "/admin/sites/toggle", h: s.handleAdminSiteToggle, auth: true, admin: true},
		{method: "GET", pattern: "/admin/sites/test", h: s.handleAdminSiteTest, auth: true, admin: true},
		{method: "POST", pattern: "/admin/sites/import", h: s.handleAdminSiteImport, auth: true, admin: true},
		{method: "GET", pattern: "/admin/spiders", h: s.handleAdminSpiders, auth: true, admin: true},
		{method: "GET", pattern: "/admin/spiders/edit", h: s.handleAdminSpiderEdit, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/save", h: s.handleAdminSpiderSave, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/delete", h: s.handleAdminSpiderDelete, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/toggle", h: s.handleAdminSpiderToggle, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/test", h: s.handleAdminSpiderTest, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/upload", h: s.handleAdminSpiderUpload, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/github-import", h: s.handleAdminSpiderGithubImport, auth: true, admin: true},
		{method: "GET", pattern: "/admin/spiders/github-browse", h: s.handleAdminSpiderGithubBrowse, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/github-import-selected", h: s.handleAdminSpiderGithubImportSelected, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/check-updates", h: s.handleAdminSpiderCheckUpdates, auth: true, admin: true},
		{method: "POST", pattern: "/admin/spiders/apply-update", h: s.handleAdminSpiderApplyUpdate, auth: true, admin: true},
		{method: "GET", pattern: "/admin/sites/parse-test", h: s.handleAdminParseTest, auth: true, admin: true},
		{method: "GET", pattern: "/admin/selfcheck", h: s.handleAdminSelfCheck, auth: true, admin: true},
		{method: "GET", pattern: "/admin/subs", h: s.handleAdminSubs, auth: true, admin: true},
		{method: "POST", pattern: "/admin/subs/save", h: s.handleAdminSubSave, auth: true, admin: true},
		{method: "POST", pattern: "/admin/subs/delete", h: s.handleAdminSubDelete, auth: true, admin: true},
		{method: "GET", pattern: "/admin/live", h: s.handleAdminLive, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/add", h: s.handleAdminLiveAdd, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/edit", h: s.handleAdminLiveEdit, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/toggle", h: s.handleAdminLiveToggle, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/delete", h: s.handleAdminLiveDelete, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/sync", h: s.handleAdminLiveSync, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/epg", h: s.handleAdminLiveEPG, auth: true, admin: true},
		{method: "POST", pattern: "/admin/live/interval", h: s.handleAdminLiveInterval, auth: true, admin: true},
		{method: "GET", pattern: "/admin/live/epg-test", h: s.handleAdminEPGTest, auth: true, admin: true},
		{method: "GET", pattern: "/admin/logs", h: s.handleAdminLogs, auth: true, admin: true},
		{method: "GET", pattern: "/admin/settings", h: s.handleAdminSettings, auth: true, admin: true},
		{method: "POST", pattern: "/admin/settings/save", h: s.handleAdminSettingsSave, auth: true, admin: true},
	}

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		rid := requestID(r)
		sw := &statusWriter{ResponseWriter: w}
		w = sw
		if rid != "" {
			// 回写给客户端，用户报障时能直接给出这个 ID 用来定位日志。
			w.Header().Set("X-Request-Id", rid)
		}
		var uid int64
		var denyReason string
		defer func() { accessLog(r, sw, rid, start, uid, denyReason, s.cfg.TrustProxy) }()

		s.observeHost(r)
		// 基础安全头
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "SAMEORIGIN")
		w.Header().Set("Referrer-Policy", "same-origin")
		w.Header().Set("Permissions-Policy", "geolocation=(), microphone=(), camera=()")
		w.Header().Set("Content-Security-Policy", cspPolicy)
		if isHTTPS(r) {
			// 只在确认走 HTTPS 时才发 HSTS：纯 HTTP 部署下发了这条，
			// 浏览器会把 http:// 强制升级到 https://，而服务端并没有 TLS，
			// 结果就是整站打不开，且用户自己很难清掉。
			w.Header().Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		path := r.URL.Path
		var matched *route
		for i := range routes {
			rt := &routes[i]
			if rt.method != r.Method && rt.method != "*" {
				continue
			}
			if rt.prefix {
				if strings.HasPrefix(path, rt.pattern) {
					matched = rt
					break
				}
				continue
			}
			if path == rt.pattern {
				matched = rt
				break
			}
		}
		if matched == nil {
			// 未命中：已登录给 404 页面，未登录回登录页
			if u := s.userFromRequest(r); u != nil {
				s.renderError(w, r, http.StatusNotFound, "页面不存在")
			} else {
				http.Redirect(w, r, "/login", http.StatusFound)
			}
			return
		}

		c := &Ctx{W: w, R: r, params: map[string]string{}}
		c.User = s.userFromRequest(r)

		if !checkSameOrigin(r) {
			denyReason = "cross-origin"
			s.renderError(w, r, http.StatusForbidden, "请求来源校验失败，请从本站页面重新操作")
			return
		}

		if rl := s.rateLimitFor(path); rl != nil && !rl.allow(clientIP(r, s.cfg.TrustProxy)) {
			denyReason = "rate-limited"
			w.Header().Set("Retry-After", "10")
			s.renderError(w, r, http.StatusTooManyRequests, "请求过于频繁，请稍后再试")
			return
		}

		if matched.auth {
			if c.User == nil {
				http.Redirect(w, r, "/login?next="+urlQueryEscape(path), http.StatusFound)
				return
			}
			if c.User.IsBanned() {
				denyReason = "banned"
				s.clearSession(w, r)
				http.Redirect(w, r, "/login?err=banned", http.StatusFound)
				return
			}
			// 每次请求校验用户仍存在（被删号立即失效）
			fresh, err := s.st.UserByID(c.User.ID)
			if err != nil || fresh.IsBanned() {
				denyReason = "user-invalid"
				s.clearSession(w, r)
				http.Redirect(w, r, "/login?err=invalid", http.StatusFound)
				return
			}
			c.User = fresh
			uid = fresh.ID
		}
		if matched.admin && !c.User.IsAdmin() {
			denyReason = "not-admin"
			s.renderError(w, r, http.StatusForbidden, "需要管理员权限")
			return
		}

		defer func() {
			if rec := recover(); rec != nil {
				logx.Errorf("请求处理 panic", logx.Fields{
					"method": r.Method,
					"path":   r.URL.Path,
					"panic":  rec,
					"stack":  string(debug.Stack()),
				})
				s.renderError(w, r, http.StatusInternalServerError, "服务异常，请稍后重试")
			}
		}()
		matched.h(c)
	})
}

func urlQueryEscape(s string) string {
	return strings.ReplaceAll(strings.ReplaceAll(s, "%", "%25"), "&", "%26")
}

// ---------- 会话 ----------

const cookieName = "xq_session"

// cspPolicy 内容安全策略。
//
// 刻意没有收紧 default-src / script-src：模板里用了大量内联 <script> 与
// onclick/onsubmit，播放器还要连各资源站的流地址，一旦收严就是整片页面
// 直接不可用。这里只锁几条零风险但确实能挡住攻击的指令：
//   - base-uri     防 <base> 劫持，把所有相对地址改道到攻击者域名
//   - form-action  防把表单偷偷提交到外部站点（凭据外带）
//   - object-src   禁掉 <object>/<embed> 这类老式插件入口
//   - frame-ancestors 与 X-Frame-Options 互为备份，挡住点击劫持
const cspPolicy = "base-uri 'self'; form-action 'self'; object-src 'none'; frame-ancestors 'self'"

func (s *Server) userFromRequest(r *http.Request) *store.User {
	c, err := r.Cookie(cookieName)
	if err != nil || c.Value == "" {
		return nil
	}
	uid, ok := s.auth.Verify(c.Value)
	if !ok {
		return nil
	}
	u, err := s.st.UserByID(uid)
	if err != nil {
		return nil
	}
	return u
}

// rateLimitFor 返回该路径适用的限流器；nil 表示不限流。
//
// 只对「会打上游」和「会被播放器高频拉取」两类路径限流。静态资源、页面
// 渲染、健康检查都不限制——它们要么不消耗外部资源，要么本身已经有缓存。
func (s *Server) rateLimitFor(path string) *limiter {
	switch path {
	case "/search", "/category", "/detail", "/play", "/tvbox/api", "/api/resolve":
		return s.rlUpstream
	case "/playlist.m3u":
		return s.rlSub
	}
	if strings.HasPrefix(path, "/sub/") || strings.HasPrefix(path, "/live/") || strings.HasPrefix(path, "/epg/") {
		return s.rlSub
	}
	return nil
}

// isHTTPS 判断本次请求是否经由 HTTPS 到达。
//
// 用户通常在 NAS 上跑容器、前面挂一层反代，容器自己只见到明文 HTTP，
// 真实协议只能从 X-Forwarded-Proto 读。只有确认是 HTTPS 才给 Cookie 加
// Secure，否则纯 HTTP 部署下登录会直接失效（浏览器拒收 Secure Cookie）。
func isHTTPS(r *http.Request) bool {
	if r.TLS != nil {
		return true
	}
	return strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https")
}

func (s *Server) setSession(w http.ResponseWriter, r *http.Request, uid int64) {
	http.SetCookie(w, &http.Cookie{
		Name:     cookieName,
		Value:    s.auth.Sign(uid),
		Path:     "/",
		HttpOnly: true,
		Secure:   isHTTPS(r),
		SameSite: http.SameSiteLaxMode,
		MaxAge:   int(s.auth.TTL().Seconds()),
	})
}

func (s *Server) clearSession(w http.ResponseWriter, r *http.Request) {
	http.SetCookie(w, &http.Cookie{
		Name: cookieName, Value: "", Path: "/", HttpOnly: true,
		Secure: isHTTPS(r), SameSite: http.SameSiteLaxMode, MaxAge: -1,
	})
}

// ---------- 渲染 ----------

func (s *Server) baseData(c *Ctx) map[string]any {
	d := map[string]any{
		"SiteName":   s.siteName(),
		"User":       c.User,
		"IsAdmin":    c.User != nil && c.User.IsAdmin(),
		"DefaultPwd": c.User != nil && c.User.DefaultPwd,
		"Path":       c.R.URL.Path,
		"Year":       time.Now().Year(),
	}
	return d
}

func (s *Server) siteName() string {
	if v := s.st.Setting("site_name", ""); v != "" {
		return v
	}
	return s.cfg.SiteName
}

func (s *Server) render(c *Ctx, page string, data map[string]any) {
	t, ok := s.pages[page]
	if !ok {
		logx.Errorf("模板不存在", logx.Fields{"page": page})
		http.Error(c.W, "模板缺失", http.StatusInternalServerError)
		return
	}
	base := s.baseData(c)
	for k, v := range data {
		base[k] = v
	}
	layout := "base.html"
	if strings.HasPrefix(page, "admin_") {
		layout = "admin_base.html"
	}
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	// 先渲染到内存再一次性写出。
	//
	// 直接写 c.W 的后果是：模板执行到一半出错（比如某个字段是 nil 却访问了
	// 它的子字段），已经写出去的半截 HTML 收不回来，浏览器拿到的是「导航栏
	// 正常、内容戛然而止」的页面——用户以为站点坏了，看日志才发现是模板错。
	// 缓冲之后能在出错时换成完整可读的错误页，并且状态码也来得及改成 500。
	var buf bytes.Buffer
	if err := t.ExecuteTemplate(&buf, layout, base); err != nil {
		logx.Errorf("模板渲染失败", logx.Fields{"page": page, "err": err})
		s.renderError(c.W, c.R, http.StatusInternalServerError, "页面渲染失败，请稍后重试")
		return
	}
	if _, err := c.W.Write(buf.Bytes()); err != nil {
		logx.Warnf("响应写出失败", logx.Fields{"page": page, "err": err})
	}
}

// livePageCache 缓存 /live 页面 content 片段的渲染结果。
//
// 直播页要把几千个频道逐个渲染成按钮，实测单核只有 ~50 QPS，而这段 HTML
// 与用户无关（用户名、管理入口、默认密码提醒都在 base 布局里）。按
// 「数据版本 + 站点名 + 30 秒时间片」做 key：同步发布新数据后 key 变化，
// 立即重渲染一次；时间片保证「更新于 N 分钟前」这类相对文案不会长期停滞。
type livePageCache struct {
	mu   sync.RWMutex
	key  string
	body string
	hits atomic.Int64
}

func (c *livePageCache) get(key string) (string, bool) {
	c.mu.RLock()
	defer c.mu.RUnlock()
	if c.key == key && c.body != "" {
		c.hits.Add(1)
		return c.body, true
	}
	return "", false
}

func (c *livePageCache) set(key, body string) {
	c.mu.Lock()
	c.key, c.body = key, body
	c.mu.Unlock()
}

// renderLive 渲染直播页：content 走缓存，base 布局每次按当前用户执行。
//
// 命中缓存时连 Groups()/Stats() 都不取——那两个方法要把几千个频道深拷贝
// 一遍，光拷贝就够吃掉可观 CPU，而命中缓存时根本用不到。
func (s *Server) renderLive(c *Ctx) {
	t, ok := s.pages["live"]
	if !ok {
		logx.Errorf("模板不存在", logx.Fields{"page": "live"})
		http.Error(c.W, "模板缺失", http.StatusInternalServerError)
		return
	}
	key := fmt.Sprintf("%d|%s|%d", s.live.Version(), s.siteName(), time.Now().Unix()/30)
	frag, hit := s.livePage.get(key)
	data := map[string]any{}
	if !hit {
		data["Groups"] = s.live.Groups()
		data["Stats"] = s.live.Stats()
		data["Base"] = s.PublicBase()
		var b strings.Builder
		if err := t.ExecuteTemplate(&b, "content", data); err != nil {
			logx.Errorf("模板渲染失败", logx.Fields{"page": "live", "err": err})
			return
		}
		frag = b.String()
		s.livePage.set(key, frag)
	}
	base := s.baseData(c)
	for k, v := range data {
		base[k] = v
	}
	// 片段由本包模板产出（变量均已转义），可以安全地作为已渲染 HTML 注入。
	base["RenderedContent"] = template.HTML(frag)
	c.W.Header().Set("Content-Type", "text/html; charset=utf-8")
	if err := t.ExecuteTemplate(c.W, "base.html", base); err != nil {
		logx.Errorf("模板渲染失败", logx.Fields{"page": "live", "err": err})
	}
}

// acceptsGzip 判断客户端是否接受 gzip；显式 "gzip;q=0" 视为拒绝。
func acceptsGzip(r *http.Request) bool {
	ae := strings.ToLower(r.Header.Get("Accept-Encoding"))
	if !strings.Contains(ae, "gzip") {
		return false
	}
	return !strings.Contains(ae, "gzip;q=0")
}

// writeTextBody 输出文本响应，客户端支持时压缩。
//
// 订阅列表动辄 1MB 以上，而且几乎全是可压缩的 ASCII 文本（实测 1.3MB →
// 约 130KB）。公网弱网、电视盒子这种场景下，省下的是十几秒的加载时间。
func writeTextBody(w http.ResponseWriter, r *http.Request, contentType string, body []byte) {
	w.Header().Set("Content-Type", contentType)
	if len(body) > 2048 && acceptsGzip(r) {
		w.Header().Set("Content-Encoding", "gzip")
		gz := gzip.NewWriter(w)
		_, _ = gz.Write(body)
		_ = gz.Close()
		return
	}
	_, _ = w.Write(body)
}

func (s *Server) renderError(w http.ResponseWriter, r *http.Request, code int, msg string) {
	c := &Ctx{W: w, R: r, User: s.userFromRequest(r)}
	t, ok := s.pages["error"]
	if !ok {
		http.Error(w, msg, code)
		return
	}
	data := s.baseData(c)
	data["Code"] = code
	data["Message"] = msg
	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(code)
	_ = t.ExecuteTemplate(w, "base.html", data)
}

// ---------- 简单登录限流 ----------

type failInfo struct {
	count int
	until time.Time
}

type guard struct {
	mu    sync.Mutex
	fails map[string]*failInfo
}

func (g *guard) blocked(ip string) bool {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.fails[ip]
	if !ok {
		return false
	}
	if time.Now().After(f.until) && f.count >= 5 {
		delete(g.fails, ip)
		return false
	}
	return f.count >= 5 && time.Now().Before(f.until)
}

func (g *guard) fail(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	f, ok := g.fails[ip]
	if !ok {
		f = &failInfo{}
		g.fails[ip] = f
	}
	f.count++
	if f.count >= 5 {
		f.until = time.Now().Add(10 * time.Minute)
	}
	// 避免无限增长
	if len(g.fails) > 5000 {
		for k := range g.fails {
			delete(g.fails, k)
			if len(g.fails) < 2500 {
				break
			}
		}
	}
}

func (g *guard) reset(ip string) {
	g.mu.Lock()
	defer g.mu.Unlock()
	delete(g.fails, ip)
}

// ---------- 小工具 ----------

func parseID(s string) int64 {
	n, _ := strconv.ParseInt(strings.TrimSpace(s), 10, 64)
	return n
}

func (s *Server) siteRefs() []vod.SiteRef {
	list, err := s.st.ListSites(true)
	if err != nil {
		return nil
	}
	out := make([]vod.SiteRef, 0, len(list))
	for i := range list {
		x := &list[i]
		ref := vod.SiteRef{Name: x.Name, API: x.API}
		if x.Kind == store.SiteKindSpider && x.Script != "" {
			ref.Spider = s.spiderOf(x)
		}
		out = append(out, ref)
	}
	return out
}

// BaseIP 探测本机出口公网 IP（用于生成订阅地址）。
func (s *Server) BaseIP() string {
	s.baseOnce.Do(func() {
		s.baseIP = detectPublicIP()
	})
	return s.baseIP
}

func detectPublicIP() string {
	endpoints := []string{
		"https://api.ipify.org",
		"https://ifconfig.me/ip",
		"https://ipinfo.io/ip",
	}
	cl := &http.Client{Timeout: 5 * time.Second}
	for _, u := range endpoints {
		req, err := http.NewRequest(http.MethodGet, u, nil)
		if err != nil {
			continue
		}
		req.Header.Set("User-Agent", "curl/8.0")
		resp, err := cl.Do(req)
		if err != nil {
			continue
		}
		buf := make([]byte, 64)
		n, _ := resp.Body.Read(buf)
		resp.Body.Close()
		ip := strings.TrimSpace(string(buf[:n]))
		if isPublicIPv4(ip) {
			return ip
		}
	}
	return ""
}

func isPublicIPv4(s string) bool {
	ip := net.ParseIP(s)
	if ip == nil || ip.To4() == nil {
		return false
	}
	return !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast()
}

// PublicBase 返回订阅基址。
// 优先级：手动配置 > 从用户访问 Host 自动学到的地址 > 探测公网 IP + 监听端口。
func (s *Server) PublicBase() string {
	if s.cfg.PublicBase != "" {
		return s.cfg.PublicBase
	}
	s.observedMu.RLock()
	ob := s.observedBase
	s.observedMu.RUnlock()
	if ob != "" {
		return ob
	}
	return s.cfg.BaseURL(s.BaseIP())
}

// internalHostSuffix 集群内常用的主机名后缀，永远不该被当成对外地址。
var internalHostSuffix = []string{
	".local", ".internal", ".localdomain", ".lan", ".home.arpa",
	".svc", ".svc.cluster.local", ".cluster.local", ".localhost",
}

// observeHost 从客户端实际访问用的 Host 学习对外地址。
// 常见于宝塔/NAT 端口映射：容器里监听 7812，外面映射成 65333，
// 光靠探测公网 IP 拿不到外部端口，必须看请求 Host。
//
// 健康检查一律不参与校准：容器编排、负载均衡、监控探针都拿容器地址来探活，
// 一旦被采纳，PublicBase() 写出去的订阅链接就会指向内网，电视端直接拉不到。
func (s *Server) observeHost(r *http.Request) {
	if s.cfg.PublicBase != "" {
		return
	}
	if r.URL != nil && r.URL.Path == "/health" {
		return
	}
	raw := strings.TrimSpace(r.Header.Get("X-Forwarded-Host"))
	if raw == "" {
		raw = strings.TrimSpace(r.Host)
	}
	if i := strings.IndexByte(raw, ','); i >= 0 {
		raw = strings.TrimSpace(raw[:i])
	}
	if raw == "" || strings.ContainsAny(raw, "/\\@ \t") {
		return
	}
	host := raw
	if h, _, err := net.SplitHostPort(raw); err == nil {
		host = h
	}
	// Docker 的 service 名、K8s 的 Pod 名可能带点（pod-7d9f.app.svc），
	// 会绕过下面「不含点就忽略」的检查；这些名字解析出来是内网地址，
	// 一旦被采纳，订阅链接就会全部指向集群内部。
	for _, suffix := range internalHostSuffix {
		if strings.HasSuffix(strings.ToLower(host), suffix) {
			return
		}
	}
	scheme := "http"
	if r.TLS != nil || strings.EqualFold(r.Header.Get("X-Forwarded-Proto"), "https") {
		scheme = "https"
	}

	ip := net.ParseIP(host)
	// 私网 / 本机访问一律忽略：健康检查、反代回源、本地 curl 都会带这种 Host，
	// 采纳它们会把已经校准好的公网地址覆盖回 127.0.0.1 或容器端口。
	if ip != nil && (ip.IsPrivate() || ip.IsLoopback() || ip.IsLinkLocalUnicast() || ip.IsUnspecified()) {
		return
	}
	base := ""
	{
		if ip == nil && (!strings.Contains(host, ".") || strings.Contains(host, "..")) {
			return
		}
		base = scheme + "://" + raw
	}

	s.observedMu.Lock()
	changed := s.observedBase != base
	s.observedBase = base
	s.observedMu.Unlock()
	if changed {
		logx.Infof("订阅地址已按访问方式校准", logx.Fields{"base": base})
	}
}
