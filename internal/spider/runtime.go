package spider

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"time"
)

// defaultDockerImage 借容器执行脚本时的兜底镜像。
// 必须在 node 之外自带 python3，否则 Python 脚本一样跑不起来。
const defaultDockerImage = "node:22-alpine"

// Lang 脚本语言。
const (
	LangJS = "js"
	LangPY = "py"
)

// ErrNoRuntime 本机没有对应的解释器。
var ErrNoRuntime = errors.New("运行环境不可用")

// scriptSeq 并发调用时保证脚本文件唯一，避免多站聚合时互相覆盖。
var scriptSeq uint64

// Result 一次调用结果。
type Result struct {
	Success bool            `json:"success"`
	Data    json.RawMessage `json:"data"`
	Error   string          `json:"error"`
	Logs    string          `json:"-"`
	Elapsed int64           `json:"elapsed_ms"`
}

// Runtime 管理爬虫脚本目录与解释器。
//
// 两种运行方式：
//   - 本机：镜像里装了 node / python3（默认镜像已包含 node，精简镜像可用 XQ_SPIDER_DOCKER 走第二种）
//   - 容器：本机没有解释器时，借一个带 node+python 的镜像执行（docker exec），
//     这样主镜像可以保持精简，又不用放弃脚本能力
type Runtime struct {
	dir      string // 脚本与 SDK 的工作目录（数据卷内，持久化）
	nodeBin  string
	pyBin    string
	docker   string // docker 可执行文件路径（可选）
	image    string // 走 docker 时用的镜像
	timeout  time.Duration
	mu       sync.Mutex
	initOnce bool

	// execMu 保护下面的解释器查找缓存
	execMu sync.Mutex
	// binChecked/binPath 缓存解释器查找结果（启动后 PATH 不会变，
	// 而聚合首页会并发起十几个脚本进程，没必要每次重扫 PATH）
	binChecked map[string]bool
	binPath    map[string]string
}

// Config 运行时配置。
type Config struct {
	Dir       string
	NodeBin   string
	PyBin     string
	DockerBin string
	Image     string
	Timeout   time.Duration
}

// NewRuntime 创建运行时。
func NewRuntime(cfg Config) *Runtime {
	if cfg.Timeout <= 0 {
		cfg.Timeout = 45 * time.Second
	}
	if cfg.NodeBin == "" {
		cfg.NodeBin = "node"
	}
	if cfg.PyBin == "" {
		cfg.PyBin = "python3"
	}
	// 借容器执行时，解释器在容器里，宿主机查不到也无所谓；
	// 所以只要配了 docker 就把镜像默认上，否刚「没设 XQ_SPIDER_IMAGE」会静默
	// 退化成「没有 node 解释器」，配了 docker 等于白配。
	if strings.TrimSpace(cfg.DockerBin) != "" && strings.TrimSpace(cfg.Image) == "" {
		cfg.Image = defaultDockerImage
	}
	return &Runtime{
		dir:        cfg.Dir,
		nodeBin:    cfg.NodeBin,
		pyBin:      cfg.PyBin,
		docker:     cfg.DockerBin,
		image:      cfg.Image,
		timeout:    cfg.Timeout,
		binChecked: map[string]bool{},
		binPath:    map[string]string{},
	}
}

// Ensure 准备目录与 SDK 文件（幂等，首次调用时写盘）。
//
// 失败时不记住失败结果：以前 initOnce 在真正初始化之前就置了 true，一旦第一次
// 初始化碰上磁盘满、目录权限不对、数据卷还没挂上之类的临时问题，后续所有调用
// 都会直接返回同一个错误，只能重启进程才能恢复。现在失败后允许下次重试。
func (r *Runtime) Ensure() error {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.initOnce {
		return nil
	}
	if err := r.ensureLocked(); err != nil {
		return err
	}
	r.initOnce = true
	return nil
}

func (r *Runtime) ensureLocked() error {
	if strings.TrimSpace(r.dir) == "" {
		return fmt.Errorf("爬虫目录未配置")
	}
	scripts := filepath.Join(r.dir, "scripts")
	sdk := filepath.Join(r.dir, "sdk")
	for _, d := range []string{scripts, sdk} {
		if err := os.MkdirAll(d, 0o755); err != nil {
			return fmt.Errorf("创建目录 %s 失败: %w", d, err)
		}
	}
	files := map[string]string{
		filepath.Join(sdk, "omnibox_sdk.js"):   sdkJS,
		filepath.Join(sdk, "spider_runner.js"): runnerJS,
		filepath.Join(sdk, "omnibox_sdk.py"):   sdkPY,
		filepath.Join(sdk, "spider_runner.py"): runnerPY,
		filepath.Join(sdk, "package.json"):     `{"name":"xq-spider-sdk","version":"1.0.0","type":"commonjs"}`,
	}
	for path, want := range files {
		if cur, err := os.ReadFile(path); err == nil && string(cur) == want {
			continue
		}
		if err := os.WriteFile(path, []byte(want), 0o644); err != nil {
			return fmt.Errorf("写入 %s 失败: %w", path, err)
		}
	}
	return nil
}

// SelfTest 自检：分别跑一次极简脚本，确认解释器与 SDK 都能用。
func (r *Runtime) SelfTest() map[string]string {
	out := map[string]string{}
	if err := r.Ensure(); err != nil {
		out["error"] = err.Error()
		return out
	}
	jsProbe := `const r=require("spider_runner");r.run({home:async()=>({class:[],list:[],ok:1})});`
	pyProbe := "from spider_runner import run, OmniBox\nasync def home(params, context):\n    return {'class': [], 'list': [], 'ok': 1}\nrun({'home': home})\n"

	if res, err := r.Run(context.Background(), LangJS, jsProbe, "home", nil, nil); err == nil {
		out["js"] = "ok：" + string(res.Data)
	} else {
		out["js"] = err.Error()
	}
	if res, err := r.Run(context.Background(), LangPY, pyProbe, "home", nil, nil); err == nil {
		out["py"] = "ok：" + string(res.Data)
	} else {
		out["py"] = err.Error()
	}
	return out
}

// Run 执行脚本方法。
func (r *Runtime) Run(ctx context.Context, lang, script, method string, params, rctx map[string]any) (*Result, error) {
	if err := r.Ensure(); err != nil {
		return nil, err
	}
	lang = NormalizeLang(lang)
	if strings.TrimSpace(script) == "" {
		return nil, fmt.Errorf("脚本内容为空")
	}
	if method == "" {
		method = "home"
	}
	if params == nil {
		params = map[string]any{}
	}
	if rctx == nil {
		rctx = map[string]any{}
	}

	ext := ".js"
	if lang == LangPY {
		ext = ".py"
	}
	// 每次调用写独立文件：多站并发时若共用 run.js，进程会互相覆盖脚本内容，
	// 导致结果串台（这是并发提速前必须修的隐患）。
	seq := atomic.AddUint64(&scriptSeq, 1)
	scriptPath := filepath.Join(r.dir, "scripts",
		fmt.Sprintf("run-%d-%d%s", os.Getpid(), seq, ext))
	defer os.Remove(scriptPath) // 执行完即清理，避免数据卷里堆满临时脚本
	if err := os.WriteFile(scriptPath, []byte(script), 0o644); err != nil {
		return nil, fmt.Errorf("写入脚本失败: %w", err)
	}

	payload, err := json.Marshal(map[string]any{
		"method": method, "params": params, "context": rctx,
	})
	if err != nil {
		return nil, err
	}

	cctx, cancel := context.WithTimeout(ctx, r.timeout)
	defer cancel()

	start := time.Now()
	var cmd *exec.Cmd
	env := append(os.Environ(),
		"PYTHONPATH="+filepath.Join(r.dir, "sdk"),
		"NODE_PATH="+filepath.Join(r.dir, "sdk"),
		"PYTHONIOENCODING=utf-8",
		"PYTHONUNBUFFERED=1",
	)
	if p, ok := r.interpreter(lang); ok {
		// exec.CommandContext 的取消默认只杀直接子进程。node/python 自己会 fork
		// 子进程，光杀父进程会留下孤儿继续跑（超时后重启又叠一层），所以让脚本
		// 单独成组，超时时整组一起收掉。
		cmd = exec.CommandContext(cctx, p, scriptPath)
		cmd.SysProcAttr = procGroupAttr()
		cmd.Cancel = func() error {
			if cmd.Process == nil {
				return nil
			}
			return killProcessGroup(cmd.Process.Pid)
		}
		cmd.Dir = filepath.Join(r.dir, "sdk")
		cmd.Env = env
	} else if r.docker != "" && r.image != "" {
		// 借容器执行：工作目录挂进去，脚本路径保持一致
		inner := r.pyBin
		if lang == LangJS {
			inner = r.nodeBin
		}
		args := []string{
			"run", "--rm", "-i",
			"-v", r.dir + ":" + r.dir,
			"-w", filepath.Join(r.dir, "sdk"),
			"-e", "PYTHONPATH=" + filepath.Join(r.dir, "sdk"),
			"-e", "NODE_PATH=" + filepath.Join(r.dir, "sdk"),
			r.image, inner, scriptPath,
		}
		cmd = exec.CommandContext(cctx, r.docker, args...)
	} else {
		return nil, fmt.Errorf("%w：本机没有 %s 解释器，可设置 XQ_SPIDER_DOCKER 走容器执行", ErrNoRuntime, langName(lang))
	}

	cmd.Stdin = bytes.NewReader(payload)
	var stdout, stderr bytes.Buffer
	cmd.Stdout = &stdout
	cmd.Stderr = &stderr

	runErr := cmd.Run()
	elapsed := time.Since(start).Milliseconds()

	if cctx.Err() != nil {
		return nil, fmt.Errorf("脚本执行超时（>%s）", r.timeout)
	}

	out := strings.TrimSpace(stdout.String())
	res := &Result{Elapsed: elapsed, Logs: tail(stderr.String(), 1600)}
	if out != "" {
		if err := json.Unmarshal([]byte(out), res); err != nil {
			snippet := out
			if len(snippet) > 300 {
				snippet = snippet[:300]
			}
			return nil, fmt.Errorf("脚本输出不是合法 JSON：%s", snippet)
		}
		if !res.Success && res.Error == "" {
			res.Error = "脚本返回失败（未提供原因）"
		}
		return res, nil
	}
	if runErr != nil {
		msg := tail(stderr.String(), 400)
		if msg == "" {
			msg = runErr.Error()
		}
		return nil, fmt.Errorf("脚本执行失败：%s", msg)
	}
	return nil, fmt.Errorf("脚本没有输出结果")
}

// interpreter 返回本机可用的解释器路径。
//
// 结果缓存起来：exec.LookPath 每次都要扫一遍 PATH，而聚合首页会并发起十几个
// 脚本进程；PATH 在进程生命周期内不会变，没必要反复查。
// 缓存的是「查过了」，不是「查到了」——没装解释器也会记住，避免每次调用都扫盘。
func (r *Runtime) interpreter(lang string) (string, bool) {
	bin := r.pyBin
	if lang == LangJS {
		bin = r.nodeBin
	}
	r.execMu.Lock()
	defer r.execMu.Unlock()
	if r.binChecked == nil {
		r.binChecked = map[string]bool{}
		r.binPath = map[string]string{}
	}
	if r.binChecked[bin] {
		p, ok := r.binPath[bin]
		return p, ok
	}
	p, err := exec.LookPath(bin)
	r.binChecked[bin] = true
	if err != nil {
		return "", false
	}
	if r.binPath == nil {
		r.binPath = map[string]string{}
	}
	r.binPath[bin] = p
	return p, true
}

// HasRuntime 报告本机是否具备解释器。
func (r *Runtime) HasRuntime(lang string) bool {
	_, ok := r.interpreter(NormalizeLang(lang))
	return ok
}

// NormalizeLang 规范语言标识。
func NormalizeLang(l string) string {
	switch strings.ToLower(strings.TrimSpace(l)) {
	case "py", "python", "python3":
		return LangPY
	default:
		return LangJS
	}
}

func langName(l string) string {
	if NormalizeLang(l) == LangPY {
		return "python3"
	}
	return "node"
}

// tail 截取末尾若干字符，便于把 stderr 放进页面。
func tail(s string, n int) string {
	s = strings.TrimSpace(s)
	r := []rune(s)
	if len(r) <= n {
		return s
	}
	return "…" + string(r[len(r)-n:])
}
