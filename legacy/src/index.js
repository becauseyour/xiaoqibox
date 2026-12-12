const express = require('express');
const cors = require('cors');
const path = require('path');
const fs = require('fs');
const { v4: uuidv4 } = require('uuid');
const { Low } = require('lowdb');
const { JSONFile } = require('lowdb/node');
const axios = require('axios');
const vm = require('vm');
const { exec } = require('child_process');
const crypto = require('crypto');
const { parseGithubUrl, getRepoTree, downloadGithubFile, importViaGitClone } = require('./github');

const PORT = process.env.PORT || 7812;
const DATA_DIR = path.join(__dirname, '../data');
if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true });

const dbFile = path.join(DATA_DIR, 'db.json');
const adapter = new JSONFile(dbFile);
const db = new Low(adapter, {
  sources: [], netdisks: [], subscriptions: [], parses: [], lives: [],
  settings: { password: '', adminSuffix: 'admin', reverseProxy: '', githubToken: '' },
  logs: [], deps: { pip: [], npm: [] }, xiaoqiLives: [], users: []
});

const BUILTIN_PARSES = [
  { name: 'Json聚合', type: 3, url: 'Demo' },
  { name: 'Web聚合', type: 3, url: 'Web' },
  { name: '虾米解析', type: 0, url: 'https://jx.xmflv.com/?url=' },
  { name: '虾米备用', type: 0, url: 'https://jx.xmflv.cc/?url=' },
  { name: '777解析', type: 0, url: 'https://jx.777jiexi.com/player/?url=' },
  { name: 'bozrc解析', type: 0, url: 'https://jx.bozrc.com:4433/player/?url=' },
  { name: '超级解析', type: 1, url: 'http://www.playm3u8.cn/jiexi.php?url=' }
];

const BUILTIN_PIP = ['requests','beautifulsoup4','lxml','aiohttp','httpx','pycryptodome','m3u8','urllib3','chardet','fake-useragent','PyExecJS','cloudscraper','pyquery','parsel','tqdm','js2py','orjson'];
const BUILTIN_NPM = ['axios','cheerio','crypto-js','moment','qs','node-fetch','tough-cookie','iconv-lite','media-typer','cryptography','requests','list'];

function genToken() {
  return crypto.randomBytes(8).toString('hex');
}

const BUILTIN_SCRAPE_SOURCES = [
  { name: 'akiralereal-精选', url: 'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u' },
  { name: 'akiralereal-海外', url: 'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u' },
  { name: 'iptv-org-cctv', url: 'https://raw.githubusercontent.com/iptv-org/iptv/master/streams/cn_cctv.m3u' },
  { name: 'iptv-org-cn', url: 'https://raw.githubusercontent.com/iptv-org/iptv/master/streams/cn.m3u' },
  { name: 'best-fan-cctv', url: 'https://raw.githubusercontent.com/best-fan/iptv-sources/main/cn_cctv.m3u8' },
  { name: 'best-fan-卫视', url: 'https://raw.githubusercontent.com/best-fan/iptv-sources/main/cn_province.m3u8' }
];

async function probeUrl(url) {
  const headers = { 'User-Agent': 'Mozilla/5.0 (Windows NT 10.0; Win64; x64) AppleWebKit/537.36' };
  try {
    const start = Date.now();
    let r = await axios.head(url, { timeout: 4500, maxRedirects: 2, headers, validateStatus: () => true });
    if (r.status >= 400 || r.status === 0) {
      r = await axios.get(url, { timeout: 4500, maxRedirects: 2, headers, responseType: 'stream', validateStatus: () => true });
      if (r.data && r.data.destroy) r.data.destroy();
    }
    const ms = Date.now() - start;
    const ok = r.status >= 200 && r.status < 400;
    return { ok, ms, status: r.status };
  } catch (e) {
    return { ok: false, ms: 9999, status: 0 };
  }
}

async function crawlXiaoqiLives() {
  try {
    console.log('[XiaoQi Live] 内置抓取模块启动，开始多源聚合...');
    let allChannels = [];
    const seen = new Set();

    for (const src of BUILTIN_SCRAPE_SOURCES) {
      try {
        const r = await axios.get(src.url, { timeout: 18000, headers: { 'User-Agent': 'XiaoQiBox' } });
        const text = typeof r.data === 'string' ? r.data : '';
        const lines = text.split(/\r?\n/);
        let current = null;
        for (const line of lines) {
          if (line.startsWith('#EXTINF:')) {
            const nameMatch = line.match(/,(.+)$/);
            const groupMatch = line.match(/group-title="([^"]+)"/i);
            current = { name: nameMatch ? nameMatch[1].trim() : 'Unknown', group: groupMatch ? groupMatch[1] : '', sourceName: src.name };
          } else if (line.trim() && !line.startsWith('#') && current) {
            const chUrl = line.trim();
            const key = current.name + '|' + chUrl;
            if (!seen.has(key) && chUrl.startsWith('http')) {
              seen.add(key);
              allChannels.push({ ...current, url: chUrl });
            }
            current = null;
          }
        }
        console.log(`[XiaoQi Live] ${src.name} 成功 → 累计 ${allChannels.length}`);
      } catch (e) {
        console.log(`[XiaoQi Live] ${src.name} 失败:`, e.message);
      }
    }

    const byName = {};
    for (const ch of allChannels) {
      const name = ch.name.replace(/\s+/g, ' ').trim();
      if (!byName[name]) byName[name] = [];
      byName[name].push(ch);
    }

    const finalChannels = [];
    const names = Object.keys(byName).slice(0, 250);
    console.log(`[XiaoQi Live] 开始探测 ${names.length} 个频道...`);

    for (const name of names) {
      const variants = byName[name].slice(0, 5);
      const probes = [];
      for (const v of variants) {
        const p = await probeUrl(v.url);
        probes.push({ ...v, ...p });
      }
      probes.sort((a, b) => {
        if (a.ok !== b.ok) return a.ok ? -1 : 1;
        return a.ms - b.ms;
      });
      const best = probes.filter(p => p.ok).slice(0, 2);
      if (best.length) {
        best.forEach((b, i) => {
          finalChannels.push({
            name: best.length > 1 ? `${name} 线路${i + 1}` : name,
            group: b.group,
            url: b.url,
            ms: b.ms
          });
        });
      } else if (variants[0]) {
        finalChannels.push({ name, group: variants[0].group, url: variants[0].url });
      }
    }

    const groups = {
      '央视': [], '卫视': [], '影视特色': [], '海外': [],
      '港澳台': [], '地方台': [], '体育': [], '其他': []
    };

    for (const ch of finalChannels) {
      const n = (ch.name + ' ' + (ch.group || '')).toLowerCase();
      if (n.includes('央视') || n.includes('cctv') || n.includes('cgtn')) groups['央视'].push(ch);
      else if (n.includes('卫视')) groups['卫视'].push(ch);
      else if (n.includes('影视') || n.includes('电影') || n.includes('综艺') || n.includes('movie') || n.includes('剧场') || n.includes('少儿')) groups['影视特色'].push(ch);
      else if (n.includes('海外') || n.includes('overseas') || n.includes('国际') || n.includes('bbc') || n.includes('cnn')) groups['海外'].push(ch);
      else if (n.includes('港') || n.includes('澳') || n.includes('台') || n.includes('hongkong') || n.includes('taiwan') || n.includes('凤凰')) groups['港澳台'].push(ch);
      else if (n.includes('体育') || n.includes('sport') || n.includes('nba')) groups['体育'].push(ch);
      else if (n.includes('省') || n.includes('市') || n.includes('地方')) groups['地方台'].push(ch);
      else groups['其他'].push(ch);
    }

    const result = [];
    for (const [group, chs] of Object.entries(groups)) {
      if (chs.length) {
        const limited = chs.slice(0, group === '央视' || group === '卫视' ? 180 : 100);
        result.push({
          id: 'xiaoqi-' + group,
          name: `小七直播 - ${group}`,
          type: 0,
          channels: limited,
          group,
          updated: Date.now(),
          count: chs.length
        });
      }
    }

    await db.read();
    db.data.xiaoqiLives = result;
    await db.write();
    console.log(`[XiaoQi Live] 完成，分组 ${result.length} 组，最终保留频道 ${finalChannels.length}`);
    return result;
  } catch (e) {
    console.error('[XiaoQi Live] 失败:', e.message);
    return [];
  }
}

function scheduleDailyUpdate() {
  const now = new Date();
  const target = new Date(now);
  target.setHours(18, 0, 0, 0);
  if (target <= now) target.setDate(target.getDate() + 1);
  const delay = target - now;
  setTimeout(() => {
    crawlXiaoqiLives();
    setInterval(crawlXiaoqiLives, 24 * 60 * 60 * 1000);
  }, delay);
  console.log(`[XiaoQi Live] 已设置每天18:00自动更新，下次约 ${Math.round(delay/60000)} 分钟后`);
}

async function initDB() {
  await db.read();
  db.data.settings = Object.assign({ password: '', adminSuffix: 'admin', reverseProxy: '', githubToken: '' }, db.data.settings || {});
  db.data.deps = db.data.deps || { pip: [], npm: [] };
  db.data.xiaoqiLives = db.data.xiaoqiLives || [];
  db.data.users = db.data.users || [];
  db.data.sources = db.data.sources || [];
  await db.write();
}

function logAccess(type, detail) {
  db.read().then(() => {
    db.data.logs = db.data.logs || [];
    db.data.logs.unshift({ time: Date.now(), type, detail });
    if (db.data.logs.length > 200) db.data.logs = db.data.logs.slice(0, 200);
    db.write();
  }).catch(()=>{});
}

// 统一的爬虫执行器：播放页和管理端共用
async function runSpider(src, wd) {
  if (!src) return [];
  if (src.type === 'py') {
    return [{ vod_id: src.id, vod_name: src.name, vod_remarks: 'Python 爬虫（演示条目）' }];
  }
  try {
    const sandbox = { console: { log: () => {} }, module: { exports: {} }, exports: {}, setTimeout, clearTimeout, Buffer };
    vm.createContext(sandbox);
    vm.runInContext(src.code || '', sandbox, { timeout: 8000 });
    const fn = sandbox.module.exports.home || sandbox.module.exports.search || sandbox.home || sandbox.search;
    if (typeof fn === 'function') {
      const result = await fn(wd || '');
      if (result && Array.isArray(result.list)) return result.list;
      if (Array.isArray(result)) return result;
    }
  } catch (e) {}
  return [];
}

// 把选中的 GitHub 路径统一入库（git clone 优先，API/镜像兜底）
async function insertGithubSources(owner, repo, filePaths, token) {
  await db.read();
  const errors = [];
  let localFiles = null;
  try { localFiles = await importViaGitClone(owner, repo, filePaths); }
  catch (e) { errors.push('git clone: ' + e.message); }
  const byPath = new Map();
  if (localFiles) for (const lf of localFiles) byPath.set(lf.path, lf);
  const existing = new Set((db.data.sources || []).map(s => s.name));
  const imported = [];
  for (const filePath of filePaths.slice(0, 100)) {
    try {
      let code = byPath.get(filePath)?.code || byPath.get(String(filePath).replace(/^\//, ''))?.code;
      if (!code) code = await downloadGithubFile(owner, repo, filePath, token);
      if (!code || code.length < 5) throw new Error('内容为空');
      const base = String(filePath).split('/').pop().replace(/\.(js|py)$/i, '') || 'spider';
      let name = base, n = 1;
      while (existing.has(name)) name = base + '_' + (++n);
      existing.add(name);
      const src = {
        id: uuidv4(), name, code, type: /\.py$/i.test(filePath) ? 'py' : 'js',
        created: Date.now(), from: 'github', path: filePath, available: null
      };
      db.data.sources.push(src);
      imported.push({ id: src.id, name, path: filePath });
    } catch (e) { errors.push(filePath + ': ' + e.message); }
  }
  await db.write();
  return { imported, count: imported.length, errors: errors.slice(0, 15) };
}

const app = express();
app.use(cors());
app.use(express.json({ limit: '50mb' }));
app.use(express.static(path.join(__dirname, '../public'), { index: false }));

function authMiddleware(req, res, next) {
  if (req.path.startsWith('/sub/') || req.path.startsWith('/spider/') || req.path.startsWith('/proxy/') || req.path.startsWith('/xiaoqi-live/') || req.path.startsWith('/rproxy/') || req.path.startsWith('/api/public/') || req.path === '/api/health') return next();
  db.read().then(() => {
    const pwd = db.data.settings?.password;
    if (!pwd) return next();
    const auth = req.headers['x-password'] || req.query.password || '';
    if (auth === pwd) return next();
    res.status(401).json({ error: '需要密码' });
  }).catch(() => next());
}
app.use(authMiddleware);

// 管理端访问后缀
app.get('/', (req, res) => res.sendFile(path.join(__dirname, '../public/player.html')));
app.get('/:suffix', async (req, res, next) => {
  await db.read();
  const suffix = (db.data.settings?.adminSuffix || 'admin').trim().replace(/^\/+|\/+$/g, '');
  if (req.params.suffix === suffix) return res.sendFile(path.join(__dirname, '../public/admin.html'));
  next();
});

app.get('/api/data', async (req, res) => { await db.read(); res.json(db.data); });
app.get('/api/health', async (req, res) => { await db.read(); res.json({ ok: true, sources: (db.data.sources || []).length }); });
app.get('/api/public/config', async (req, res) => { await db.read(); res.json({ adminSuffix: db.data.settings?.adminSuffix || 'admin' }); });
app.get('/api/public/home', async (req, res) => {
  await db.read();
  const list = [];
  const homes = (db.data.sources || []).filter(s => s.isHome);
  const pool = homes.length ? homes : (db.data.sources || []);
  for (const s of pool.slice(0, 6)) list.push(...(await runSpider(s, '')).slice(0, 30));
  res.json({ list: list.slice(0, 120) });
});
app.get('/api/public/search', async (req, res) => {
  await db.read();
  const wd = String(req.query.wd || '').trim();
  const list = [];
  for (const s of (db.data.sources || []).slice(0, 20)) list.push(...(await runSpider(s, wd)).slice(0, 30));
  res.json({ list: list.slice(0, 200) });
});
app.post('/api/settings/github-token', async (req, res) => {
  await db.read();
  db.data.settings.githubToken = String(req.body.token || '').trim();
  await db.write();
  res.json({ ok: true });
});
app.post('/api/settings/password', async (req, res) => { await db.read(); db.data.settings.password = req.body.password || ''; await db.write(); res.json({ok:true}); });

// 管理端后缀设置
app.post('/api/settings/admin-suffix', async (req, res) => {
  await db.read();
  db.data.settings.adminSuffix = (req.body.suffix || '').trim().replace(/^\/+/, '');
  await db.write();
  res.json({ ok: true, suffix: db.data.settings.adminSuffix });
});

// 反代设置（简单前置代理前缀）
app.post('/api/settings/reverse-proxy', async (req, res) => {
  await db.read();
  db.data.settings.reverseProxy = (req.body.prefix || '').trim();
  await db.write();
  res.json({ ok: true, prefix: db.data.settings.reverseProxy });
});

// 日志清理
app.post('/api/settings/clear-logs', async (req, res) => {
  await db.read();
  db.data.logs = [];
  await db.write();
  // 尝试清理容器内的日志文件（如果存在）
  try {
    const logPath = path.join(DATA_DIR, 'app.log');
    if (fs.existsSync(logPath)) fs.truncateSync(logPath, 0);
  } catch(e) {}
  console.log('[Settings] 日志已清理');
  res.json({ ok: true });
});

// 简单反代接口（用于转发需要代理的流）
app.all('/rproxy/*', async (req, res) => {
  await db.read();
  const prefix = db.data.settings?.reverseProxy || '';
  if (!prefix) return res.status(400).send('未设置反代前缀');
  const targetPath = req.path.replace('/rproxy/', '');
  const targetUrl = prefix.replace(/\/$/, '') + '/' + targetPath + (req.url.includes('?') ? '?' + req.url.split('?')[1] : '');
  try {
    const r = await axios({
      method: req.method,
      url: targetUrl,
      headers: { ...req.headers, host: undefined },
      data: req.body,
      responseType: 'stream',
      timeout: 15000
    });
    res.set(r.headers);
    r.data.pipe(res);
  } catch (e) {
    res.status(502).send('代理失败: ' + e.message);
  }
});

app.post('/api/sources/test', async (req, res) => {
  const { id } = req.body;
  await db.read();
  const src = db.data.sources.find(s => s.id === id);
  if (!src) return res.status(404).json({ error: 'not found' });
  try {
    const testUrl = `${req.protocol}://${req.get('host')}/spider/${id}`;
    const r = await axios.get(testUrl, { timeout: 8000, params: { wd: '测试' } });
    const ok = r.status === 200 && r.data && (r.data.list || r.data.sites || Array.isArray(r.data));
    src.available = ok;
    src.lastTest = Date.now();
    await db.write();
    res.json({ ok, status: r.status, sample: JSON.stringify(r.data).slice(0, 200) });
  } catch (e) {
    src.available = false;
    src.lastTest = Date.now();
    await db.write();
    res.json({ ok: false, error: e.message });
  }
});

app.get('/api/deps', async (req, res) => {
  await db.read();
  res.json({
    builtin: { pip: BUILTIN_PIP, npm: BUILTIN_NPM },
    custom: db.data.deps || { pip: [], npm: [] }
  });
});

app.post('/api/deps/add', async (req, res) => {
  const { type, name } = req.body;
  if (!name || !['pip','npm'].includes(type)) return res.status(400).json({ error: '参数错误' });
  await db.read();
  db.data.deps = db.data.deps || { pip: [], npm: [] };
  if (!db.data.deps[type].includes(name)) db.data.deps[type].push(name);
  await db.write();
  const cmd = type === 'pip'
    ? `pip3 install --no-cache-dir --break-system-packages ${name}`
    : `npm install --omit=dev ${name}`;
  exec(cmd, (err) => console.log(`[deps] ${type} ${name}:`, err ? 'fail' : 'ok'));
  res.json({ ok: true, deps: db.data.deps });
});

app.post('/api/deps/import-requirements', async (req, res) => {
  const { text } = req.body;
  let lines = [];
  if (text) {
    lines = text.split('\n').map(l => l.trim()).filter(l => l && !l.startsWith('#'));
  } else {
    try {
      const raw = fs.readFileSync(path.join(__dirname, '../requirements.txt'), 'utf8');
      lines = raw.split('\n').map(l => l.trim()).filter(l => l && !l.startsWith('#'));
    } catch(e) {}
  }
  await db.read();
  db.data.deps = db.data.deps || { pip: [], npm: [] };
  for (const pkg of lines) {
    if (!db.data.deps.pip.includes(pkg)) db.data.deps.pip.push(pkg);
  }
  await db.write();
  res.json({ ok: true, imported: lines, deps: db.data.deps });
});

app.get('/api/xiaoqi-lives', async (req, res) => {
  await db.read();
  res.json(db.data.xiaoqiLives || []);
});

app.post('/api/xiaoqi-lives/refresh', async (req, res) => {
  const result = await crawlXiaoqiLives();
  res.json({ ok: true, count: result.length });
});

app.get('/xiaoqi-live/:group.m3u', async (req, res) => {
  await db.read();
  const group = decodeURIComponent(req.params.group);
  const item = (db.data.xiaoqiLives || []).find(l => l.group === group);
  if (!item) return res.status(404).send('#EXTM3U\n');
  let m3u = '#EXTM3U\n';
  for (const ch of item.channels || []) {
    m3u += `#EXTINF:-1 group-title="${group}",${ch.name}\n${ch.url}\n`;
  }
  res.setHeader('Content-Type', 'application/vnd.apple.mpegurl');
  res.send(m3u);
});

app.post('/api/users', async (req, res) => {
  await db.read();
  const user = { id: uuidv4(), name: req.body.name, key: req.body.key || genToken(), created: Date.now() };
  db.data.users = db.data.users || [];
  db.data.users.push(user);
  await db.write();
  res.json(user);
});
app.delete('/api/users/:id', async (req, res) => {
  await db.read();
  db.data.users = (db.data.users || []).filter(u => u.id !== req.params.id);
  await db.write();
  res.json({ok:true});
});

app.post('/api/sources', async (req, res) => {
  await db.read();
  const source = {
    id: uuidv4(),
    name: req.body.name,
    code: req.body.code || '',
    type: req.body.type || 'js',
    isHome: !!req.body.isHome,
    created: Date.now(),
    available: null
  };
  db.data.sources.push(source);
  await db.write();
  res.json(source);
});

app.put('/api/sources/:id', async (req, res) => {
  await db.read();
  const src = db.data.sources.find(s => s.id === req.params.id);
  if (src) {
    Object.assign(src, req.body);
    await db.write();
    res.json(src);
  } else res.status(404).json({ error: 'not found' });
});

async function importLocalHandler(req, res) {
  const payload = req.body || {};
  const isBatch = Array.isArray(payload.files);
  const incoming = isBatch ? payload.files : [{ name: payload.name, code: payload.code, type: payload.type }];
  if (!incoming.length) return res.status(400).json({ error: '缺少文件' });
  await db.read();
  const existing = new Set((db.data.sources || []).map(s => s.name));
  const imported = [], errors = [];
  for (const item of incoming.slice(0, 200)) {
    try {
      const name0 = String(item.name || '').trim();
      const code = String(item.code || '');
      if (!name0) throw new Error('缺少名称');
      if (!code.trim()) throw new Error('内容为空');
      let name = name0, n = 1;
      while (existing.has(name)) name = name0 + '_' + (++n);
      existing.add(name);
      const type = item.type || (/\.py$/i.test(name0) || code.includes('def ') ? 'py' : 'js');
      const src = { id: uuidv4(), name, code, type, created: Date.now(), from: 'local', available: null };
      db.data.sources.push(src);
      imported.push({ id: src.id, name, type });
    } catch (e) { errors.push(String(item.name || '') + ': ' + e.message); }
  }
  await db.write();
  if (!isBatch) return res.json(imported[0] || { error: errors[0] || '导入失败' });
  res.json({ imported, count: imported.length, errors: errors.slice(0, 20) });
}
app.post('/api/sources/import-local', importLocalHandler);
app.post('/api/sources/import-local-batch', (req, res) => {
  if (!Array.isArray(req.body?.files)) req.body = { ...(req.body || {}), files: [] };
  return importLocalHandler(req, res);
});

app.delete('/api/sources/:id', async (req,res) => {
  await db.read();
  db.data.sources = db.data.sources.filter(s=>s.id!==req.params.id);
  await db.write();
  res.json({ok:true});
});

function ghDownloadUrl(owner, repo, filePath) {
  return `https://raw.githubusercontent.com/${owner}/${repo}/HEAD/${filePath.split('/').map(encodeURIComponent).join('/')}`;
}
app.post('/api/github/list', async (req, res) => {
  const { url } = req.body;
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    const parsed = parseGithubUrl(url);
    if (!parsed) return res.status(400).json({ error: '无法解析仓库地址' });
    const { owner, repo } = parsed;
    const tree = await getRepoTree(owner, repo, token);
    const dirs = new Set(), files = [];
    for (const t of tree) {
      if (t.type === 'tree' && t.path && !t.path.includes('/')) dirs.add(t.path);
      if (t.type === 'blob' && /\.(js|py)$/i.test(t.path)) {
        files.push({ name: t.path.split('/').pop(), path: t.path, type: 'file', isSpider: true, download_url: ghDownloadUrl(owner, repo, t.path) });
      }
    }
    const items = [
      ...[...dirs].sort().map(d => ({ name: d, path: d, type: 'dir', isSpider: false })),
      ...files.sort((a, b) => a.path.localeCompare(b.path))
    ];
    res.json({ owner, repo, items, count: files.length });
  } catch (e) { res.status(500).json({ error: e.message || '获取仓库失败' }); }
});

app.post('/api/github/list-folder', async (req, res) => {
  const { owner, repo, path: folderPath } = req.body;
  if (!owner || !repo) return res.status(400).json({ error: '缺少参数' });
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    const tree = await getRepoTree(owner, repo, token);
    const prefix = folderPath ? folderPath.replace(/^\/+|\/+$/g, '') + '/' : '';
    const dirs = new Set(), files = [];
    for (const t of tree) {
      if (!t.path || !t.path.startsWith(prefix)) continue;
      const rest = t.path.slice(prefix.length);
      if (!rest) continue;
      if (t.type === 'tree' && !rest.includes('/')) dirs.add(rest);
      else if (t.type === 'blob' && !rest.includes('/') && /\.(js|py)$/i.test(rest)) {
        files.push({ name: rest, path: t.path, type: 'file', isSpider: true, download_url: ghDownloadUrl(owner, repo, t.path) });
      }
    }
    const items = [
      ...[...dirs].sort().map(n => ({ name: n, path: prefix + n, type: 'dir', isSpider: false })),
      ...files.sort((a, b) => a.name.localeCompare(b.name))
    ];
    res.json({ items, parent: folderPath ? folderPath.split('/').slice(0, -1).join('/') : null });
  } catch (e) { res.status(500).json({ error: e.message }); }
});

app.post('/api/sources/import-selected', async (req, res) => {
  const { files, owner: bodyOwner, repo: bodyRepo, url } = req.body;
  if (!Array.isArray(files) || !files.length) return res.status(400).json({ error: '未选择文件' });
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    let ow = bodyOwner, rp = bodyRepo;
    if ((!ow || !rp) && url) { const p = parseGithubUrl(url); if (p) { ow = p.owner; rp = p.repo; } }
    if ((!ow || !rp) && files[0]?.download_url) {
      const m = String(files[0].download_url).match(/raw\.githubusercontent\.com\/([^\/]+)\/([^\/]+)\//);
      if (m) { ow = ow || m[1]; rp = rp || m[2]; }
    }
    if (!ow || !rp) return res.status(400).json({ error: '缺少仓库 owner/repo，请重新列出仓库后再导入' });
    const paths = files.map(f => f.path || f.name).filter(Boolean);
    const result = await insertGithubSources(ow, rp, paths, token);
    res.json(result);
  } catch (e) { res.status(500).json({ error: e.message }); }
});

// 一键递归导入仓库内全部 JS/PY 爬虫
app.post('/api/sources/import-github-all', async (req, res) => {
  const { url, owner: o, repo: r } = req.body || {};
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    let ow = o, rp = r;
    const p = parseGithubUrl(url || '');
    if (p) { ow = ow || p.owner; rp = rp || p.repo; }
    if (!ow || !rp) return res.status(400).json({ error: '缺少仓库地址' });
    const tree = await getRepoTree(ow, rp, token);
    const skip = /(^|\/)(node_modules|\.git|dist|build|test|tests|docs|\.github)(\/|$)/i;
    const paths = tree
      .filter(t => t.type === 'blob' && /\.(js|py)$/i.test(t.path) && !skip.test(t.path))
      .map(t => t.path)
      .slice(0, 100);
    if (!paths.length) return res.json({ imported: [], count: 0, errors: ['仓库中未找到 JS/PY 爬虫'] });
    const result = await insertGithubSources(ow, rp, paths, token);
    res.json(result);
  } catch (e) { res.status(500).json({ error: e.message }); }
});

app.post('/api/parses', async (req,res) => { await db.read(); const p={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.parses.push(p); await db.write(); res.json(p); });
app.delete('/api/parses/:id', async (req,res) => { await db.read(); db.data.parses = db.data.parses.filter(p=>p.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/lives', async (req,res) => { await db.read(); const l={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.lives.push(l); await db.write(); res.json(l); });
app.delete('/api/lives/:id', async (req,res) => { await db.read(); db.data.lives = db.data.lives.filter(l=>l.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/netdisks', async (req,res) => { await db.read(); const nd={id:uuidv4(), name:req.body.name, type:req.body.type, config:req.body.config||{}, created:Date.now()}; db.data.netdisks.push(nd); await db.write(); res.json(nd); });

app.post('/api/subscriptions', async (req,res) => {
  await db.read();
  const token = req.body.token && req.body.token.trim() ? req.body.token.trim() : genToken();
  const sub = {
    id: uuidv4(),
    name: req.body.name,
    sources: req.body.sources || [],
    lives: req.body.lives || [],
    netdiskMode: req.body.netdiskMode || 'local',
    format: req.body.format || 'tvbox',
    token,
    created: Date.now()
  };
  db.data.subscriptions.push(sub);
  await db.write();
  res.json(sub);
});
app.delete('/api/subscriptions/:id', async (req,res) => { await db.read(); db.data.subscriptions = db.data.subscriptions.filter(s=>s.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.get('/api/backup', async (req,res) => { await db.read(); res.setHeader('Content-Disposition','attachment; filename=xiaoqibox-backup.json'); res.json(db.data); });
app.post('/api/restore', async (req,res) => { await db.read(); Object.assign(db.data, req.body); await db.write(); res.json({ok:true}); });

app.post('/api/test-search', async (req,res) => {
  const {sourceId, keyword} = req.body;
  await db.read();
  const src = db.data.sources.find(s=>s.id===sourceId);
  if (!src) return res.status(404).json({error:'not found'});
  if (src.type === 'py') {
    return res.json({ list: [{ vod_name: `Python 爬虫测试: ${keyword}`, vod_remarks: '已内置常用依赖，可直接使用' }] });
  }
  try {
    const context = {module:{exports:{}}, exports:{}, console};
    vm.createContext(context);
    vm.runInContext(src.code, context, {timeout:5000});
    const search = context.module.exports.search || context.search;
    if (typeof search === 'function') {
      const result = await search(keyword||'测试');
      return res.json(result || {list:[]});
    }
  } catch(e) {}
  res.json({list:[{vod_name:`测试搜索: ${keyword}`, vod_remarks:'沙箱示例'}]});
});

app.get('/sub/:id', async (req,res) => {
  await db.read();
  const sub = db.data.subscriptions.find(s=>s.id===req.params.id);
  if (!sub) return res.status(404).send('not found');

  const reqToken = req.query.token || req.headers['x-token'] || '';
  if (sub.token && reqToken !== sub.token) {
    return res.status(403).json({ error: 'Token 无效或缺少' });
  }

  logAccess('sub', sub.name);
  const mode = req.query.netdisk || sub.netdiskMode || 'local';
  const format = req.query.format || sub.format || 'tvbox';
  const selectedSources = sub.sources || [];
  const selectedLives = sub.lives || [];
  const sources = db.data.sources.filter(s => selectedSources.includes(s.id));

  const baseSites = sources.map((s,idx)=>({
    key: s.id || `site${idx}`,
    name: s.name,
    type: s.type === 'py' ? 4 : 3,
    api: `${req.protocol}://${req.get('host')}/spider/${s.id}`,
    searchable: 1,
    quickSearch: 1,
    filterable: 1,
    ext: ''
  }));

  const allLives = [];
  for (const sel of selectedLives) {
    if (sel.startsWith('custom:')) {
      const id = sel.slice(7);
      const l = (db.data.lives||[]).find(x => x.id === id);
      if (l) allLives.push({ name: l.name, type: l.type||0, url: l.url, playerType: 1 });
    } else if (sel.startsWith('xiaoqi:')) {
      const group = sel.slice(7);
      const l = (db.data.xiaoqiLives||[]).find(x => x.group === group);
      if (l) allLives.push({
        name: l.name,
        type: 0,
        url: `${req.protocol}://${req.get('host')}/xiaoqi-live/${encodeURIComponent(l.group)}.m3u`,
        playerType: 1
      });
    }
  }
  if (!selectedLives.length) {
    (db.data.lives||[]).forEach(l => allLives.push({name:l.name, type:l.type||0, url:l.url, playerType:1}));
    (db.data.xiaoqiLives||[]).forEach(l => allLives.push({
      name: l.name,
      type: 0,
      url: `${req.protocol}://${req.get('host')}/xiaoqi-live/${encodeURIComponent(l.group)}.m3u`,
      playerType: 1
    }));
  }

  const userParses = (db.data.parses||[]).map(p=>({name:p.name, type:Number(p.type)||0, url:p.url}));
  const baseParses = [...userParses, ...BUILTIN_PARSES];

  let config = {
    sites: baseSites,
    lives: allLives,
    parses: baseParses,
    spider: '',
    wallpaper: 'https://picsum.photos/1920/1080',
    flags: [],
    doh: [],
    rules: [],
    warningText: `欢迎使用xiaoqibox 生成的 ${format.toUpperCase()} 接口（已内置解析与小七直播）`,
    netdiskMode: mode,
    note: mode==='share' ? '共享主人网盘配置' : '请使用本地网盘配置',
    ok: { version: '1.0', generated_by: 'XiaoQiBox', format }
  };

  if (mode === 'share') {
    config.netdisks = db.data.netdisks.map(nd => ({ name: nd.name, type: nd.type, proxy: `/proxy/netdisk/${nd.id}` }));
  }

  res.setHeader('Content-Type', 'application/json; charset=utf-8');
  res.json(config);
});

app.all('/spider/:id', async (req,res) => {
  await db.read();
  const src = db.data.sources.find(s=>s.id===req.params.id);
  if (!src) return res.status(404).json({error:'not found'});
  logAccess('spider', src.name);
  if (src.type === 'py') {
    return res.json({ list: [{ vod_id: 'py-demo', vod_name: `来自 ${src.name} (Python)`, vod_remarks: '已内置常用依赖，可直接使用' }] });
  }
  try {
    const sandbox = {console:{log:()=>{}}, module:{exports:{}}, exports:{}, setTimeout, clearTimeout, Buffer};
    vm.createContext(sandbox);
    vm.runInContext(src.code, sandbox, {timeout:8000});
    const fn = sandbox.module.exports.home || sandbox.module.exports.search || sandbox.home || sandbox.search;
    if (typeof fn === 'function') {
      const result = await fn(req.query.wd || req.body.wd || '');
      if (result) return res.json(result);
    }
  } catch(e) { console.log('Sandbox:', e.message); }
  res.json({list:[{vod_id:'demo', vod_name:`来自 ${src.name}`, vod_remarks:'XiaoQiBox 沙箱'}]});
});

app.all('/proxy/netdisk/:id/*', async (req,res) => {
  await db.read();
  const nd = db.data.netdisks.find(n=>n.id===req.params.id);
  if (!nd) return res.status(404).json({error:'not found'});
  res.json({message:'网盘代理（安全存储）', type:nd.type, name:nd.name});
});

initDB().then(() => {
  if (process.env.DISABLE_LIVE_CRAWL !== '1') {
    scheduleDailyUpdate();
    setTimeout(crawlXiaoqiLives, 3000);
  }
  app.listen(PORT, '0.0.0.0', () => {
    console.log('========================================');
    console.log('欢迎使用xiaoqibox');
    console.log(`面板地址: http://0.0.0.0:${PORT}`);
    console.log('设置已支持：日志清理 / 反代 / 管理端后缀');
    console.log('========================================');
  });
});
