package main

import (
	"context"
	"embed"
	"errors"
	"log"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"github.com/becauseyour/xiaoqibox/internal/auth"
	"github.com/becauseyour/xiaoqibox/internal/config"
	"github.com/becauseyour/xiaoqibox/internal/live"
	"github.com/becauseyour/xiaoqibox/internal/logx"
	"github.com/becauseyour/xiaoqibox/internal/store"
	"github.com/becauseyour/xiaoqibox/internal/web"
)

//go:embed all:web
var assets embed.FS

// version 由构建参数注入。
var version = "dev"

func main() {
	cfg := config.Load()

	// 日志级别：XQ_LOG_LEVEL，兼容旧的 XQ_DEBUG=1。
	lvl, ok := logx.ParseLevel(cfg.LogLevel, logx.Info)
	if !ok {
		lvl = logx.Info
	}
	if cfg.Debug {
		lvl = logx.Debug
	}
	logx.SetLevel(lvl)
	// 标准库 log 也要跟着走 stdout，避免混到 stderr 里分不清顺序。
	log.SetFlags(log.LstdFlags)
	log.SetOutput(os.Stdout)

	logx.Infof("服务启动中", logx.Fields{"version": version, "port": cfg.Port, "data_dir": cfg.DataDir})

	for _, w := range cfg.Validate() {
		logx.Warnf("配置项有误，已自动修正", logx.Fields{"detail": w})
	}

	st, err := store.Open(cfg.DataDir)
	if err != nil {
		log.Fatalf("数据库初始化失败: %v", err)
	}
	defer st.Close()

	if err := st.Migrate(); err != nil {
		log.Fatalf("数据库升级失败: %v", err)
	}
	if err := st.SeedSites(); err != nil {
		logx.Warnf("初始化资源站失败", logx.Fields{"err": err})
	}
	if err := st.SeedLiveSources(); err != nil {
		logx.Warnf("初始化直播源失败", logx.Fields{"err": err})
	}

	// 运维参数：重置管理员密码
	if len(os.Args) > 1 && os.Args[1] == "--reset-admin" {
		pwd := auth.RandomPassword(12)
		hash, err := auth.HashPassword(pwd)
		if err != nil {
			log.Fatalf("生成密码失败: %v", err)
		}
		u, err := st.UserByName(cfg.AdminUser)
		if err != nil {
			users, _ := st.ListUsers()
			for i := range users {
				if users[i].IsAdmin() {
					u = &users[i]
					break
				}
			}
		}
		if u == nil {
			log.Fatalf("未找到管理员账号，无法重置")
		}
		if err := st.SetUserPassword(u.ID, hash); err != nil {
			log.Fatalf("重置失败: %v", err)
		}
		_ = st.SetUserStatus(u.ID, store.StatusActive)
		_ = st.SetUserRole(u.ID, store.RoleAdmin)
		logx.Infof("管理员密码已重置", logx.Fields{"user": u.Username, "password": pwd})
		return
	}

	// 管理员账号：未显式指定时统一用 admin，登录后页面会提醒尽快修改。
	adminPwd := cfg.AdminPassword
	if adminPwd == "" {
		adminPwd = "admin"
	}
	hash, err := auth.HashPassword(adminPwd)
	if err != nil {
		log.Fatalf("生成管理员密码失败: %v", err)
	}
	created, err := st.EnsureAdmin(cfg.AdminUser, adminPwd, hash)
	if err != nil {
		log.Fatalf("初始化管理员失败: %v", err)
	}
	if created && adminPwd == "admin" {
		_ = st.SetDefaultPwd(1, true)
	}
	// 与上面那句呼应：显式指定了强密码的账号不该继续挂「请修改默认密码」
	// 的横幅。反过来，把密码改回 admin 时也要把标记补回来，否则提醒就丢了。
	if created && adminPwd != "admin" && adminPwd != "" {
		_ = st.SetDefaultPwd(1, false)
	}
	// 老库升级：密码仍是 admin 的历史账号补上提醒标记（只校验一次，不常驻）。
	users, _ := st.ListUsers()
	for i := range users {
		if !users[i].DefaultPwd && auth.CheckPassword(users[i].PasswordHash, "admin") {
			_ = st.SetDefaultPwd(users[i].ID, true)
		}
	}
	if created {
		log.Printf("")
		log.Printf("==================================================")
		log.Printf("  管理员账号已创建")
		log.Printf("  用户名: %s", cfg.AdminUser)
		log.Printf("  密  码: %s", adminPwd)
		log.Printf("  请登录后到「我的」页面立即修改密码")
		log.Printf("==================================================")
		log.Printf("")
	}

	// 会话密钥持久化，避免重启后所有用户被登出
	secret := cfg.SessionSecret
	if secret == "" {
		secret = loadOrCreateSecret(filepath.Join(cfg.DataDir, "session.key"))
	}
	authMgr := auth.NewManager(secret, 30*24*time.Hour)

	speedtest := os.Getenv("XQ_SPEEDTEST") != "0"
	keep := 2 // 每个频道保留几条最快线路
	if v := os.Getenv("XQ_SPEEDTEST_KEEP"); v != "" {
		if n, err := strconv.Atoi(v); err == nil && n > 0 && n <= 11 {
			keep = n
		}
	}
	liveMgr := live.NewManager(st, cfg.DataDir, time.Duration(cfg.LiveInterval)*time.Hour, speedtest, keep)

	srv, err := web.New(cfg, st, authMgr, liveMgr, assets)
	if err != nil {
		log.Fatalf("初始化 Web 服务失败: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	liveMgr.Run(ctx, nil)
	// 后台预热首页与分类缓存：用户打开页面时直接读缓存，不再被慢站拖住。
	srv.StartCacheWarmer(ctx)
	// 每日清理过期数据、整理库文件并轮转备份。
	st.StartMaintenance(ctx, cfg.DataDir)

	httpSrv := &http.Server{
		Addr:              ":" + cfg.Port,
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 15 * time.Second,
		ReadTimeout:       60 * time.Second,
		WriteTimeout:      120 * time.Second,
		IdleTimeout:       120 * time.Second,
	}

	go func() {
		logx.Infof("开始监听", logx.Fields{"addr": "0.0.0.0:" + cfg.Port})
		if err := httpSrv.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
			log.Fatalf("HTTP 服务启动失败: %v", err)
		}
	}()

	// 启动后延迟探测公网 IP，用于日志里直接给出订阅地址
	go func() {
		time.Sleep(2 * time.Second)
		base := srv.PublicBase()
		logx.Infof("当前订阅基址", logx.Fields{"base": base, "hint": "用浏览器打开页面后会自动校准为实际访问地址"})
		logx.Infof("客户端订阅地址", logx.Fields{"url": base + "/playlist.m3u", "token": "在「我的」页面查看"})
		if strings.Contains(base, "127.0.0.1") {
			logx.Warnf("未能自动探测公网 IP", logx.Fields{"hint": "用浏览器从外网打开一次页面即可自动校准，或设 XQ_PUBLIC_BASE", "port": cfg.Port})
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit
	logx.Infof("收到退出信号，正在关闭", nil)
	cancel()
	shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 8*time.Second)
	defer shutdownCancel()
	_ = httpSrv.Shutdown(shutdownCtx)
}

// loadOrCreateSecret 读取或生成持久化的会话密钥。
func loadOrCreateSecret(path string) string {
	if b, err := os.ReadFile(path); err == nil {
		if s := strings.TrimSpace(string(b)); len(s) >= 16 {
			return s
		}
	}
	s := auth.RandomToken(32)
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err == nil {
		_ = os.WriteFile(path, []byte(s), 0o600)
	}
	return s
}
