const express = require('express');
const cors = require('cors');
const path = require('path');
const fs = require('fs');
const { v4: uuidv4 } = require('uuid');
const { Low } = require('lowdb');
const { JSONFile } = require('lowdb/node');
const axios = require('axios');
const vm = require('vm');

const PORT = process.env.PORT || 7812;
const DATA_DIR = path.join(__dirname, '../data');
if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true });

const dbFile = path.join(DATA_DIR, 'db.json');
const adapter = new JSONFile(dbFile);
const db = new Low(adapter, {
  sources: [], netdisks: [], subscriptions: [], parses: [], lives: [], settings: { password: '', adminSuffix: 'admin' }, logs: []
});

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
  if (req.path.startsWith('/sub/') || req.path.startsWith('/spider/') || req.path.startsWith('/proxy/') || req.path.startsWith('/api/public/')) return next();
  db.read().then(() => {
    const pwd = db.data.settings?.password;
    if (!pwd) return next();
    const auth = req.headers['x-password'] || req.query.password || '';
    if (auth === pwd) return next();
    res.status(401).json({ error: '需要密码' });
  }).catch(() => next());
}
app.use(authMiddleware);

// Public APIs for player
app.get('/api/public/config', async (req, res) => {
  await db.read();
  res.json({ adminSuffix: db.data.settings?.adminSuffix || 'admin' });
});

app.get('/api/public/home', async (req, res) => {
  await db.read();
  const homeSrc = db.data.sources.find(s => s.isHome) || db.data.sources[0];
  if (!homeSrc) return res.json({ list: [] });
  try {
    if (homeSrc.type === 'py') {
      return res.json({ list: [{ vod_id: 'home', vod_name: '欢迎使用 XiaoQiBox', vod_remarks: '请添加爬虫源' }] });
    }
    const sandbox = { console: { log: ()=>{} }, module: { exports: {} }, exports: {}, setTimeout, clearTimeout, Buffer };
    vm.createContext(sandbox);
    vm.runInContext(homeSrc.code, sandbox, { timeout: 5000 });
    const fn = sandbox.module.exports.home || sandbox.home;
    if (typeof fn === 'function') {
      const r = await fn();
      return res.json(r || { list: [] });
    }
  } catch(e) {}
  res.json({ list: [{ vod_id: 'demo', vod_name: 'XiaoQiBox 播放页', vod_remarks: '添加爬虫后搜索即可' }] });
});

app.get('/api/public/search', async (req, res) => {
  const wd = req.query.wd || '';
  await db.read();
  const results = [];
  for (const src of db.data.sources.slice(0, 8)) {
    try {
      if (src.type === 'py') continue;
      const sandbox = { console: { log: ()=>{} }, module: { exports: {} }, exports: {}, setTimeout, clearTimeout, Buffer };
      vm.createContext(sandbox);
      vm.runInContext(src.code, sandbox, { timeout: 6000 });
      const search = sandbox.module.exports.search || sandbox.search;
      if (typeof search === 'function') {
        const r = await search(wd);
        if (r && Array.isArray(r.list)) results.push(...r.list.map(it => ({ ...it, _source: src.name })));
      }
    } catch(e) {}
  }
  res.json({ list: results.slice(0, 40) });
});

// Dynamic admin route
app.get('/:suffix', async (req, res, next) => {
  await db.read();
  const suffix = (db.data.settings?.adminSuffix || 'admin').replace(/^\/+|\/+$/g, '');
  if (req.params.suffix === suffix) {
    return res.sendFile(path.join(__dirname, '../public/admin.html'));
  }
  next();
});

app.get('/', (req, res) => res.sendFile(path.join(__dirname, '../public/player.html')));

app.get('/api/data', async (req, res) => { await db.read(); res.json(db.data); });
app.post('/api/settings/password', async (req, res) => { await db.read(); db.data.settings.password = req.body.password || ''; await db.write(); res.json({ok:true}); });
app.post('/api/settings/admin-suffix', async (req, res) => {
  await db.read();
  let s = (req.body.suffix || 'admin').replace(/^\/+|\/+$/g, '').replace(/[^a-zA-Z0-9_-]/g, '') || 'admin';
  db.data.settings.adminSuffix = s;
  await db.write();
  res.json({ ok: true, adminSuffix: s });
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
  }
  res.json(src || {});
});

app.delete('/api/sources/:id', async (req, res) => {
  await db.read();
  db.data.sources = db.data.sources.filter(s => s.id !== req.params.id);
  await db.write();
  res.json({ok:true});
});

app.post('/api/sources/import-local', async (req, res) => {
  await db.read();
  const { name, code, type } = req.body;
  const source = {
    id: uuidv4(),
    name: name || 'local',
    code: code || '',
    type: type || (code && (code.includes('def ') || code.includes('import ')) ? 'py' : 'js'),
    created: Date.now(),
    from: 'local'
  };
  db.data.sources.push(source);
  await db.write();
  res.json(source);
});

async function downloadGithubFile(owner, repo, filePath, token) {
  const apiPath = filePath.split('/').map(encodeURIComponent).join('/');
  const headers = { 'User-Agent': 'XiaoQiBox/1.0', 'Accept': 'application/vnd.github.v3+json' };
  if (token) headers.Authorization = token.startsWith('Bearer ') || token.startsWith('token ') ? token : `token ${token}`;
  const axiosOpts = { timeout: 20000, headers, responseType: 'text', validateStatus: () => true, family: 4 };
  try {
    const r = await axios.get(`https://api.github.com/repos/${owner}/${repo}/contents/${apiPath}`, { headers, timeout: 25000, validateStatus: () => true, family: 4 });
    if (r.status < 400 && r.data && r.data.content) {
      return Buffer.from(String(r.data.content).replace(/\n/g, ''), 'base64').toString('utf-8');
    }
  } catch (e) {}
  const encodedPath = filePath.split('/').map(encodeURIComponent).join('/');
  const candidates = [
    `https://cdn.jsdelivr.net/gh/${owner}/${repo}@HEAD/${encodedPath}`,
    `https://fastly.jsdelivr.net/gh/${owner}/${repo}@HEAD/${encodedPath}`,
    `https://ghproxy.net/https://raw.githubusercontent.com/${owner}/${repo}/HEAD/${encodedPath}`,
    `https://mirror.ghproxy.com/https://raw.githubusercontent.com/${owner}/${repo}/HEAD/${encodedPath}`,
    `https://raw.gitmirror.com/${owner}/${repo}/HEAD/${encodedPath}`,
    `https://raw.githubusercontent.com/${owner}/${repo}/HEAD/${encodedPath}`
  ];
  let lastErr = '';
  for (const url of candidates) {
    try {
      const r = await axios.get(url, { timeout: 20000, headers: { 'User-Agent': 'XiaoQiBox/1.0' }, responseType: 'text', validateStatus: () => true, family: 4 });
      if (r.status >= 400) { lastErr = 'HTTP ' + r.status; continue; }
      const body = typeof r.data === 'string' ? r.data : String(r.data);
      if (body && body.length > 0) return body;
      lastErr = 'empty';
    } catch (e) { lastErr = e.message || String(e); }
  }
  throw new Error('文件下载失败（服务器无法访问 GitHub）。请用本地文件导入，或配置代理/Token。' + lastErr);
}

app.post('/api/github/list', async (req, res) => {
  const { url } = req.body;
  if (!url || !url.includes('github.com')) return res.status(400).json({ error: '请提供 GitHub 仓库地址' });
  try {
    const parts = url.replace(/https?:\/\/github\.com\//, '').split('/').filter(Boolean);
    const owner = parts[0];
    const repo = parts[1];
    if (!owner || !repo) return res.status(400).json({ error: '无法解析仓库地址' });
    const api = `https://api.github.com/repos/${owner}/${repo}/contents`;
    const r = await axios.get(api, { timeout: 15000, headers: { 'User-Agent': 'XiaoQiBox' }, family: 4 });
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
    const r = await axios.get(api, { timeout: 15000, headers: { 'User-Agent': 'XiaoQiBox' }, family: 4 });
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
  const { files, owner, repo } = req.body;
  if (!Array.isArray(files) || !files.length) return res.status(400).json({ error: '未选择文件' });
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    const imported = [];
    const errors = [];
    for (const f of files.slice(0, 50)) {
      try {
        let code;
        if (f.path && owner && repo) {
          code = await downloadGithubFile(owner, repo, f.path, token);
        } else if (f.download_url) {
          const cr = await axios.get(f.download_url, { timeout: 15000, family: 4, validateStatus: () => true });
          if (cr.status >= 400) throw new Error('HTTP ' + cr.status);
          code = typeof cr.data === 'string' ? cr.data : JSON.stringify(cr.data);
        } else {
          errors.push(f.name || 'unknown');
          continue;
        }
        const type = (f.name || f.path || '').endsWith('.py') ? 'py' : 'js';
        const source = {
          id: uuidv4(),
          name: (f.name || f.path || 'spider').replace(/\.(js|py)$/i, ''),
          code,
          type,
          created: Date.now(),
          from: 'github',
          path: f.path || ''
        };
        db.data.sources.push(source);
        imported.push({ id: source.id, name: source.name });
      } catch (e) {
        errors.push((f.path || f.name || '') + ': ' + e.message);
      }
    }
    await db.write();
    res.json({ imported, count: imported.length, errors: errors.slice(0, 10) });
  } catch (e) {
    res.status(500).json({ error: e.message });
  }
});

app.post('/api/sources/import-github-all', async (req, res) => {
  const { url } = req.body;
  if (!url || !url.includes('github.com')) return res.status(400).json({ error: '请提供 GitHub 仓库地址' });
  try {
    const parts = url.replace(/https?:\/\/github\.com\//, '').split('/').filter(Boolean);
    const owner = parts[0];
    const repo = parts[1];
    if (!owner || !repo) return res.status(400).json({ error: '无法解析仓库地址' });
    await db.read();
    const token = db.data.settings?.githubToken || '';
    async function listAll(p = '') {
      const api = `https://api.github.com/repos/${owner}/${repo}/contents/${p}`;
      const r = await axios.get(api, { timeout: 20000, headers: { 'User-Agent': 'XiaoQiBox' }, family: 4 });
      let files = [];
      for (const item of r.data || []) {
        if (item.type === 'file' && (item.name.endsWith('.js') || item.name.endsWith('.py'))) files.push(item);
        else if (item.type === 'dir' && files.length < 100) {
          const sub = await listAll(item.path);
          files = files.concat(sub);
          if (files.length > 100) break;
        }
      }
      return files.slice(0, 80);
    }
    const files = await listAll();
    const imported = [];
    const errors = [];
    for (const f of files) {
      try {
        const code = await downloadGithubFile(owner, repo, f.path, token);
        const type = f.name.endsWith('.py') ? 'py' : 'js';
        const source = { id: uuidv4(), name: f.name.replace(/\.(js|py)$/, ''), code, type, created: Date.now(), from: 'github', path: f.path };
        db.data.sources.push(source);
        imported.push(source.name);
      } catch (e) { errors.push(f.path + ': ' + e.message); }
    }
    await db.write();
    res.json({ imported, count: imported.length, errors: errors.slice(0, 10) });
  } catch (e) {
    res.status(500).json({ error: e.message || '导入失败' });
  }
});

app.post('/api/parses', async (req,res) => { await db.read(); const p={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.parses.push(p); await db.write(); res.json(p); });
app.delete('/api/parses/:id', async (req,res) => { await db.read(); db.data.parses = db.data.parses.filter(p=>p.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/lives', async (req,res) => { await db.read(); const l={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.lives.push(l); await db.write(); res.json(l); });
app.delete('/api/lives/:id', async (req,res) => { await db.read(); db.data.lives = db.data.lives.filter(l=>l.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/netdisks', async (req,res) => { await db.read(); const nd={id:uuidv4(), name:req.body.name, type:req.body.type, config:req.body.config||{}, created:Date.now()}; db.data.netdisks.push(nd); await db.write(); res.json(nd); });

app.post('/api/subscriptions', async (req,res) => {
  await db.read();
  const sub = { id: uuidv4(), name: req.body.name, sources: req.body.sources || [], netdiskMode: req.body.netdiskMode || 'local', format: req.body.format || 'tvbox', created: Date.now() };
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
  if (src.type === 'py') return res.json({ list: [{ vod_name: `Python 爬虫测试: ${keyword}`, vod_remarks: 'PY 沙箱示例' }] });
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
    key: s.id || `site${idx}`, name: s.name, type: s.type === 'py' ? 4 : 3,
    api: `${req.protocol}://${req.get('host')}/spider/${s.id}`, searchable: 1, quickSearch: 1, filterable: 1, ext: ''
  }));
  const baseLives = (db.data.lives||[]).map(l=>({name:l.name, type:l.type||0, url:l.url, playerType:1}));
  const baseParses = (db.data.parses||[]).map(p=>({name:p.name, type:p.type||0, url:p.url}));
  let config = {
    sites: baseSites, lives: baseLives, parses: baseParses, spider: '', wallpaper: 'https://picsum.photos/1920/1080',
    flags: [], doh: [], rules: [], warningText: `欢迎使用xiaoqibox 生成的 ${format.toUpperCase()} 接口`,
    netdiskMode: mode, note: mode==='share' ? '此订阅使用面板主人的网盘配置（通过安全代理）' : '此订阅请使用客户端本地网盘配置',
    ok: { version: '1.0', generated_by: 'XiaoQiBox', format }
  };
  if (mode === 'share') config.netdisks = db.data.netdisks.map(nd => ({ name: nd.name, type: nd.type, proxy: `/proxy/netdisk/${nd.id}` }));
  res.setHeader('Content-Type', 'application/json; charset=utf-8');
  res.json(config);
});

app.all('/spider/:id', async (req,res) => {
  await db.read();
  const src = db.data.sources.find(s=>s.id===req.params.id);
  if (!src) return res.status(404).json({error:'not found'});
  logAccess('spider', src.name);
  if (src.type === 'py') return res.json({ list: [{ vod_id: 'py-demo', vod_name: `来自 ${src.name} (Python)`, vod_remarks: 'Python 爬虫' }] });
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
    console.log('播放页: /   管理端: /admin (后缀可改)');
    console.log('========================================');
  });
});
