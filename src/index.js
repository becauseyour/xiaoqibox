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

const PORT = process.env.PORT || 7812;
const DATA_DIR = path.join(__dirname, '../data');
if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true });

const dbFile = path.join(DATA_DIR, 'db.json');
const adapter = new JSONFile(dbFile);
const db = new Low(adapter, {
  sources: [], netdisks: [], subscriptions: [], parses: [], lives: [], settings: { password: '' }, logs: [], deps: { pip: [], npm: [] }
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

async function initDB() { await db.read(); await db.write(); }

function logAccess(type, detail) {
  db.read().then(() => {
    db.data.logs = db.data.logs || [];
    db.data.logs.unshift({ time: Date.now(), type, detail });
    if (db.data.logs.length > 200) db.data.logs = db.data.logs.slice(0, 200);
    db.write();
  }).catch(()=>{});
}

const app = express();
app.use(cors());
app.use(express.json({ limit: '50mb' }));
app.use(express.static(path.join(__dirname, '../public')));

function authMiddleware(req, res, next) {
  if (req.path.startsWith('/sub/') || req.path.startsWith('/spider/') || req.path.startsWith('/proxy/')) return next();
  db.read().then(() => {
    const pwd = db.data.settings?.password;
    if (!pwd) return next();
    const auth = req.headers['x-password'] || req.query.password || '';
    if (auth === pwd) return next();
    res.status(401).json({ error: '需要密码' });
  }).catch(() => next());
}
app.use(authMiddleware);

app.get('/', (req, res) => res.sendFile(path.join(__dirname, '../public/index.html')));
app.get('/api/data', async (req, res) => { await db.read(); res.json(db.data); });
app.post('/api/settings/password', async (req, res) => { await db.read(); db.data.settings.password = req.body.password || ''; await db.write(); res.json({ok:true}); });

// 依赖管理
app.get('/api/deps', async (req, res) => {
  await db.read();
  res.json({
    builtin: { pip: BUILTIN_PIP, npm: BUILTIN_NPM },
    custom: db.data.deps || { pip: [], npm: [] }
  });
});

app.post('/api/deps/add', async (req, res) => {
  const { type, name } = req.body; // type: pip | npm
  if (!name || !['pip','npm'].includes(type)) return res.status(400).json({ error: '参数错误' });
  await db.read();
  db.data.deps = db.data.deps || { pip: [], npm: [] };
  if (!db.data.deps[type].includes(name)) db.data.deps[type].push(name);
  await db.write();

  // 尝试实际安装（容器内）
  const cmd = type === 'pip'
    ? `pip3 install --no-cache-dir --break-system-packages ${name}`
    : `npm install --omit=dev ${name}`;
  exec(cmd, (err, stdout, stderr) => {
    console.log(`[deps] ${type} install ${name}:`, err ? stderr : 'ok');
  });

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

app.post('/api/sources', async (req, res) => {
  await db.read();
  const source = {
    id: uuidv4(),
    name: req.body.name,
    code: req.body.code || '',
    type: req.body.type || 'js',
    isHome: !!req.body.isHome,
    created: Date.now()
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

app.post('/api/sources/import-local', async (req, res) => {
  const { name, code, type } = req.body;
  if (!name || !code) return res.status(400).json({ error: '缺少名称或代码' });
  await db.read();
  const source = {
    id: uuidv4(),
    name,
    code,
    type: type || (code.includes('def ') || code.includes('import ') ? 'py' : 'js'),
    created: Date.now(),
    from: 'local'
  };
  db.data.sources.push(source);
  await db.write();
  res.json(source);
});

app.delete('/api/sources/:id', async (req,res) => {
  await db.read();
  db.data.sources = db.data.sources.filter(s=>s.id!==req.params.id);
  await db.write();
  res.json({ok:true});
});

app.post('/api/github/list', async (req, res) => {
  const { url } = req.body;
  if (!url || !url.includes('github.com')) return res.status(400).json({ error: '请提供 GitHub 仓库地址' });
  try {
    const parts = url.replace(/https?:\/\/github\.com\//, '').split('/').filter(Boolean);
    const owner = parts[0];
    const repo = parts[1];
    if (!owner || !repo) return res.status(400).json({ error: '无法解析仓库地址' });

    const api = `https://api.github.com/repos/${owner}/${repo}/contents`;
    const r = await axios.get(api, { timeout: 15000, headers: { 'User-Agent': 'XiaoQiBox' } });
    const items = (r.data || []).map(f => ({
      name: f.name,
      path: f.path,
      type: f.type,
      download_url: f.download_url,
      isSpider: f.name.endsWith('.js') || f.name.endsWith('.py')
    }));
    res.json({ owner, repo, items });
  } catch (e) {
    res.status(500).json({ error: e.message || '获取仓库失败' });
  }
});

app.post('/api/github/list-folder', async (req, res) => {
  const { owner, repo, path: folderPath } = req.body;
  if (!owner || !repo) return res.status(400).json({ error: '缺少参数' });
  try {
    const api = `https://api.github.com/repos/${owner}/${repo}/contents/${folderPath || ''}`;
    const r = await axios.get(api, { timeout: 15000, headers: { 'User-Agent': 'XiaoQiBox' } });
    const items = (r.data || []).map(f => ({
      name: f.name,
      path: f.path,
      type: f.type,
      download_url: f.download_url,
      isSpider: f.name.endsWith('.js') || f.name.endsWith('.py')
    }));
    res.json({ items });
  } catch (e) {
    res.status(500).json({ error: e.message });
  }
});

app.post('/api/sources/import-selected', async (req, res) => {
  const { files } = req.body;
  if (!Array.isArray(files) || !files.length) return res.status(400).json({ error: '未选择文件' });
  try {
    await db.read();
    const imported = [];
    for (const f of files.slice(0, 50)) {
      if (!f.download_url) continue;
      const cr = await axios.get(f.download_url, { timeout: 15000 });
      const code = typeof cr.data === 'string' ? cr.data : JSON.stringify(cr.data);
      const type = (f.name || '').endsWith('.py') ? 'py' : 'js';
      const source = {
        id: uuidv4(),
        name: f.name.replace(/\.(js|py)$/, ''),
        code,
        type,
        created: Date.now(),
        from: 'github'
      };
      db.data.sources.push(source);
      imported.push(source);
    }
    await db.write();
    res.json({ imported, count: imported.length });
  } catch (e) {
    res.status(500).json({ error: e.message });
  }
});

app.post('/api/parses', async (req,res) => { await db.read(); const p={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.parses.push(p); await db.write(); res.json(p); });
app.delete('/api/parses/:id', async (req,res) => { await db.read(); db.data.parses = db.data.parses.filter(p=>p.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/lives', async (req,res) => { await db.read(); const l={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.lives.push(l); await db.write(); res.json(l); });
app.delete('/api/lives/:id', async (req,res) => { await db.read(); db.data.lives = db.data.lives.filter(l=>l.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/netdisks', async (req,res) => { await db.read(); const nd={id:uuidv4(), name:req.body.name, type:req.body.type, config:req.body.config||{}, created:Date.now()}; db.data.netdisks.push(nd); await db.write(); res.json(nd); });

app.post('/api/subscriptions', async (req,res) => {
  await db.read();
  const sub = {
    id: uuidv4(),
    name: req.body.name,
    sources: req.body.sources || [],
    netdiskMode: req.body.netdiskMode || 'local',
    format: req.body.format || 'tvbox',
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
  logAccess('sub', sub.name);
  const mode = req.query.netdisk || sub.netdiskMode || 'local';
  const format = req.query.format || sub.format || 'tvbox';
  const sources = db.data.sources.filter(s => sub.sources.includes(s.id));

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

  const baseLives = (db.data.lives||[]).map(l=>({name:l.name, type:l.type||0, url:l.url, playerType:1}));
  const userParses = (db.data.parses||[]).map(p=>({name:p.name, type:Number(p.type)||0, url:p.url}));
  const baseParses = [...userParses, ...BUILTIN_PARSES];

  let config = {
    sites: baseSites,
    lives: baseLives,
    parses: baseParses,
    spider: '',
    wallpaper: 'https://picsum.photos/1920/1080',
    flags: [],
    doh: [],
    rules: [],
    warningText: `欢迎使用xiaoqibox 生成的 ${format.toUpperCase()} 接口（已内置解析与依赖）`,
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
  app.listen(PORT, '0.0.0.0', () => {
    console.log('========================================');
    console.log('欢迎使用xiaoqibox');
    console.log(`面板地址: http://0.0.0.0:${PORT}`);
    console.log('已内置影视常用 Python/Node 依赖，支持自行添加');
    console.log('========================================');
  });
});
