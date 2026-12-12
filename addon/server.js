// XiaoQiBox 增强服务（sidecar）：给 OmniBox beta 补上它缺的能力
// - GitHub 批量导入走 git clone，绕开 OmniBox 原生 github/import 的匿名 403 限流
// - 本地 .js/.py 文件批量导入
// - 小七直播多源聚合
// - 单端口合并：对外只暴露 7812，根路径透传 OmniBox 主界面，/xq 为增强页
// 数据全部通过 OmniBox 自身 API 写入，爬虫在 OmniBox 原生界面直接可用
const express = require('express');
const path = require('path');
const fs = require('fs');
const axios = require('axios');
const { parseRepoUrl, cloneRepo, cleanup, isDisplayable } = require('./github');
const omni = require('./omni');
const lives = require('./lives');
const { httpProxy, attachWsProxy } = require('./proxy');

const PORT = process.env.ADDON_PORT || 7812;
const DATA_DIR = path.join(__dirname, '../data');
if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true });

const app = express();
const PUBLIC_DIR = path.join(__dirname, 'public');

// ===== 增强页（单端口下挂在 /xq，静态资源与 m3u 都在该前缀下）=====
// 控制中心：长按「我的」进入，聚合所有管理入口
app.get('/xq/control', (req, res) => res.sendFile(path.join(PUBLIC_DIR, 'control.html')));
app.get('/xq', (req, res) => res.sendFile(path.join(PUBLIC_DIR, 'index.html')));
app.use('/xq', express.static(PUBLIC_DIR));

// ===== 增强 API =====
// 注意：express.json() 只挂在 /api/xq 上，绝不能全局 use，否则会消费掉
// 要走代理转发给 OmniBox 的其它 POST 请求的 body，导致原生 POST API 失效。
const xqApi = express.Router();
xqApi.use(express.json({ limit: '50mb' }));

xqApi.get('/health', async (req, res) => {
  let omniOk = false;
  try { const r = await axios.get(omni.BASE + '/health', { timeout: 5000 }); omniOk = r.data?.status === 'ok'; } catch (_) {}
  res.json({ ok: true, omni: omniOk, omniApi: omni.BASE, mode: 'single-port' });
});

// GitHub：用 git clone 取树，不受 REST API 限流
xqApi.post('/github/tree', async (req, res) => {
  const { url, token } = req.body;
  const p = parseRepoUrl(url);
  if (!p) return res.status(400).json({ error: '无法解析 GitHub 仓库地址' });
  let result = null;
  try {
    result = await cloneRepo(p.owner, p.repo, token);
    const files = result.files.filter(f => isDisplayable(f.path)).map(f => ({ name: f.name, path: f.path, type: 'file', isSpider: true }));
    res.json({ owner: p.owner, repo: p.repo, items: files, count: files.length });
  } catch (e) {
    res.status(500).json({ error: e.message });
  } finally { if (result) cleanup(result.tmp); }
});

// GitHub：选中文件导入到 OmniBox（git clone 兜底 + 逐个创建源）
xqApi.post('/github/import', async (req, res) => {
  const { url, token, paths } = req.body;
  const p = parseRepoUrl(url);
  if (!p) return res.status(400).json({ error: '无法解析仓库地址' });
  if (!Array.isArray(paths) || !paths.length) return res.status(400).json({ error: '未选择文件' });
  let result = null;
  try {
    result = await cloneRepo(p.owner, p.repo, token);
    const byPath = new Map(result.files.map(f => [f.path, f]));
    const existing = new Set((await omni.listSpiders()).map(s => s.name));
    const imported = [], errors = [];
    for (const fp of paths.slice(0, 100)) {
      try {
        const f = byPath.get(fp) || byPath.get(String(fp).replace(/^\//, ''));
        if (!f) throw new Error('仓库中找不到该文件');
        let name = f.name.replace(/\.(js|py)$/i, ''), n = 1;
        while (existing.has(name)) name = f.name.replace(/\.(js|py)$/i, '') + '_' + (++n);
        existing.add(name);
        const s = await omni.createSpider(name, f.code, { isPy: /\.py$/i.test(f.name) });
        imported.push({ ...s, path: fp });
      } catch (e) { errors.push(fp + ': ' + e.message); }
    }
    res.json({ imported, count: imported.length, errors });
  } catch (e) {
    res.status(500).json({ error: e.message });
  } finally { if (result) cleanup(result.tmp); }
});

// 本地文件批量导入
xqApi.post('/local/import', async (req, res) => {
  const files = req.body?.files;
  if (!Array.isArray(files) || !files.length) return res.status(400).json({ error: '未选择文件' });
  try {
    const existing = new Set((await omni.listSpiders()).map(s => s.name));
    const imported = [], errors = [];
    for (const f of files.slice(0, 200)) {
      try {
        let base = String(f.name || '').trim() || 'spider';
        let name = base.replace(/\.(js|py|txt)$/i, ''), n = 1;
        while (existing.has(name)) name = base.replace(/\.(js|py|txt)$/i, '') + '_' + (++n);
        existing.add(name);
        const s = await omni.createSpider(name, String(f.code || ''), { isPy: /\.py$/i.test(f.name) });
        imported.push(s);
      } catch (e) { errors.push(String(f.name || '') + ': ' + e.message); }
    }
    res.json({ imported, count: imported.length, errors });
  } catch (e) { res.status(500).json({ error: e.message }); }
});

// 小七直播：聚合后托管 m3u 文件，再把 URL 写入 OmniBox IPTV（OmniBox 要求 M3U 类型必须提供 URL）
xqApi.post('/lives/refresh', async (req, res) => {
  try {
    const groups = await lives.buildGroups();
    const liveDir = path.join(PUBLIC_DIR, 'lives');
    if (!fs.existsSync(liveDir)) fs.mkdirSync(liveDir, { recursive: true });
    // 单端口：m3u 文件通过 /xq/lives/ 对外提供
    const base = (req.body?.baseUrl || `${req.protocol}://${req.get('host')}`).replace(/\/$/, '');
    const result = [];
    for (const g of groups) {
      try {
        const file = `xiaoqi-${encodeURIComponent(g.group)}.m3u`;
        fs.writeFileSync(path.join(liveDir, file), g.content, 'utf-8');
        const url = `${base}/xq/lives/${file}`;
        const r = await omni.addIptv(g.name, url, g.content);
        result.push({ name: g.name, count: g.count, id: r?.id, url });
      } catch (e) { result.push({ name: g.name, count: g.count, error: e.message }); }
    }
    res.json({ ok: true, groups: result });
  } catch (e) { res.status(500).json({ error: e.message }); }
});

app.use('/api/xq', xqApi);

// 每天 18:00 自动更新小七直播
function scheduleLives() {
  const now = new Date();
  const t = new Date(now); t.setHours(18, 0, 0, 0);
  if (t <= now) t.setDate(t.getDate() + 1);
  setTimeout(async () => {
    try { await lives.buildGroups(); } catch (_) {}
    setInterval(() => { lives.buildGroups().catch(() => {}); }, 24 * 60 * 60 * 1000);
  }, t - now);
}

// ===== 兜底：其余全部反向代理到 OmniBox 原生界面/API（单端口关键）=====
app.use(httpProxy);

const server = app.listen(PORT, '0.0.0.0', () => {
  console.log(`XiaoQiBox 单端口服务 http://0.0.0.0:${PORT}`);
  console.log(`  /            -> OmniBox 原生主界面 (代理到 127.0.0.1:${process.env.OMNIBOX_PORT || 7023})`);
  console.log(`  /xq          -> XiaoQiBox 增强页`);
  console.log(`  /api/xq/*    -> 增强 API`);
  if (process.env.XQ_LIVE_AUTOREFRESH === '1') scheduleLives();
});

// WebSocket upgrade 一并转发，保证 OmniBox 前端实时能力可用
attachWsProxy(server);
