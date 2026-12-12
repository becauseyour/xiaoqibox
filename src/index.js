const express = require('express');
const cors = require('cors');
const path = require('path');
const fs = require('fs');
const { v4: uuidv4 } = require('uuid');
const { Low } = require('lowdb');
const { JSONFile } = require('lowdb/node');
const axios = require('axios');
const vm = require('vm');
const { parseGithubUrl, getRepoTree, downloadGithubFile, importViaGitClone } = require('./github');

const PORT = process.env.PORT || 7812;
const DATA_DIR = path.join(__dirname, '../data');
if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true });
const db = new Low(new JSONFile(path.join(DATA_DIR, 'db.json')), {
  sources: [], netdisks: [], subscriptions: [], parses: [], lives: [], settings: { password: '', adminSuffix: 'admin' }, logs: []
});
async function initDB() { await db.read(); await db.write(); }

const app = express();
app.use(cors());
app.use(express.json({ limit: '50mb' }));
app.use(express.static(path.join(__dirname, '../public'), { index: false }));

app.get('/api/public/config', async (req, res) => { await db.read(); res.json({ adminSuffix: db.data.settings?.adminSuffix || 'admin' }); });
app.get('/api/health', async (req, res) => { await db.read(); res.json({ ok: true, sources: (db.data.sources||[]).length }); });
app.get('/api/data', async (req, res) => { await db.read(); res.json(db.data); });
app.get('/', (req, res) => res.sendFile(path.join(__dirname, '../public/player.html')));
app.get('/:suffix', async (req, res, next) => {
  await db.read();
  const suffix = (db.data.settings?.adminSuffix || 'admin').replace(/^\/+|\/+$/g, '');
  if (req.params.suffix === suffix) return res.sendFile(path.join(__dirname, '../public/admin.html'));
  next();
});

app.post('/api/settings/password', async (req, res) => { await db.read(); db.data.settings.password = req.body.password || ''; await db.write(); res.json({ok:true}); });
app.post('/api/settings/admin-suffix', async (req, res) => {
  await db.read();
  db.data.settings.adminSuffix = (req.body.suffix || 'admin').replace(/^\/+|\/+$/g, '').replace(/[^a-zA-Z0-9_-]/g, '') || 'admin';
  await db.write(); res.json({ ok: true, adminSuffix: db.data.settings.adminSuffix });
});
app.post('/api/settings/github-token', async (req, res) => {
  await db.read(); db.data.settings.githubToken = (req.body.token || '').trim(); await db.write(); res.json({ ok: true });
});

app.post('/api/sources', async (req, res) => {
  await db.read();
  const source = { id: uuidv4(), name: req.body.name, code: req.body.code || '', type: req.body.type || 'js', isHome: !!req.body.isHome, created: Date.now() };
  db.data.sources.push(source); await db.write(); res.json(source);
});
app.put('/api/sources/:id', async (req, res) => {
  await db.read(); const src = db.data.sources.find(s => s.id === req.params.id);
  if (!src) return res.status(404).json({ error: 'not found' });
  Object.assign(src, req.body); await db.write(); res.json(src);
});
app.delete('/api/sources/:id', async (req, res) => {
  await db.read(); db.data.sources = db.data.sources.filter(s => s.id !== req.params.id); await db.write(); res.json({ ok: true });
});
app.post('/api/sources/import-local', async (req, res) => {
  const { name, code, type } = req.body;
  if (!name || !code) return res.status(400).json({ error: '缺少名称或代码' });
  await db.read();
  const source = { id: uuidv4(), name, code, type: type || (code.includes('def ') ? 'py' : 'js'), created: Date.now(), from: 'local' };
  db.data.sources.push(source); await db.write(); res.json(source);
});

app.post('/api/github/list', async (req, res) => {
  const { url } = req.body;
  if (!url || !String(url).includes('github.com')) return res.status(400).json({ error: '请提供 GitHub 仓库地址' });
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    const parsed = parseGithubUrl(url);
    if (!parsed) return res.status(400).json({ error: '无法解析仓库地址' });
    const { owner, repo } = parsed;
    const tree = await getRepoTree(owner, repo, token);
    const items = (tree || []).filter(t => t.type === 'blob' && /\.(js|py)$/i.test(t.path)).map(t => ({
      name: t.path.split('/').pop(), path: t.path, type: 'file', isSpider: true
    }));
    res.json({ owner, repo, items, count: items.length });
  } catch (e) {
    res.status(500).json({ error: e.message || '获取仓库失败' });
  }
});

app.post('/api/sources/import-selected', async (req, res) => {
  const { files, owner, repo, url } = req.body;
  if (!Array.isArray(files) || !files.length) return res.status(400).json({ error: '未选择文件' });
  try {
    await db.read();
    const token = db.data.settings?.githubToken || '';
    let ow = owner, rp = repo;
    if ((!ow || !rp) && url) {
      const p = parseGithubUrl(url);
      if (p) { ow = p.owner; rp = p.repo; }
    }
    if (!ow || !rp) return res.status(400).json({ error: '缺少仓库 owner/repo' });
    const imported = [], errors = [];
    const existingNames = new Set((db.data.sources || []).map(s => s.name));
    const paths = files.map(f => f.path || f.name).filter(Boolean);
    let localFiles = null;
    try { localFiles = await importViaGitClone(ow, rp, paths); } catch (e) { errors.push('git: ' + e.message); }
    const byPath = new Map();
    if (localFiles) for (const lf of localFiles) byPath.set(lf.path, lf);
    for (const f of files.slice(0, 80)) {
      try {
        const filePath = f.path || f.name;
        if (!filePath) continue;
        let code = byPath.get(filePath)?.code || byPath.get(String(filePath).replace(/^\//, ''))?.code;
        if (!code) code = await downloadGithubFile(ow, rp, filePath, token);
        if (!code || code.length < 5) throw new Error('内容为空');
        const baseName = (f.name || filePath).split('/').pop().replace(/\.(js|py)$/i, '');
        let name = baseName, n = 1;
        while (existingNames.has(name)) name = baseName + '_' + (++n);
        existingNames.add(name);
        const type = /\.py$/i.test(filePath) ? 'py' : 'js';
        const source = { id: uuidv4(), name, code, type, created: Date.now(), from: 'github', path: filePath };
        db.data.sources.push(source);
        imported.push({ id: source.id, name, path: filePath });
      } catch (e) { errors.push((f.path || f.name || '') + ': ' + e.message); }
    }
    await db.write();
    res.json({ imported, count: imported.length, errors: errors.slice(0, 15) });
  } catch (e) { res.status(500).json({ error: e.message }); }
});

app.post('/api/parses', async (req,res) => { await db.read(); const p={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.parses.push(p); await db.write(); res.json(p); });
app.delete('/api/parses/:id', async (req,res) => { await db.read(); db.data.parses = db.data.parses.filter(p=>p.id!==req.params.id); await db.write(); res.json({ok:true}); });
app.post('/api/lives', async (req,res) => { await db.read(); const l={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.lives.push(l); await db.write(); res.json(l); });
app.delete('/api/lives/:id', async (req,res) => { await db.read(); db.data.lives = db.data.lives.filter(l=>l.id!==req.params.id); await db.write(); res.json({ok:true}); });
app.post('/api/netdisks', async (req,res) => { await db.read(); const nd={id:uuidv4(), name:req.body.name, type:req.body.type, config:req.body.config||{}, created:Date.now()}; db.data.netdisks.push(nd); await db.write(); res.json(nd); });
app.post('/api/subscriptions', async (req,res) => {
  await db.read();
  const sub = { id: uuidv4(), name: req.body.name, sources: req.body.sources || [], netdiskMode: req.body.netdiskMode || 'local', format: req.body.format || 'tvbox', created: Date.now() };
  db.data.subscriptions.push(sub); await db.write(); res.json(sub);
});
app.delete('/api/subscriptions/:id', async (req,res) => { await db.read(); db.data.subscriptions = db.data.subscriptions.filter(s=>s.id!==req.params.id); await db.write(); res.json({ok:true}); });
app.get('/api/backup', async (req,res) => { await db.read(); res.json(db.data); });
app.post('/api/restore', async (req,res) => { await db.read(); Object.assign(db.data, req.body); await db.write(); res.json({ok:true}); });
app.post('/api/test-search', async (req,res) => {
  const {sourceId, keyword} = req.body; await db.read();
  const src = db.data.sources.find(s=>s.id===sourceId);
  if (!src) return res.status(404).json({error:'not found'});
  res.json({list:[{vod_name:`测试: ${keyword}`, vod_remarks: src.name}]});
});
app.get('/sub/:id', async (req,res) => {
  await db.read();
  const sub = db.data.subscriptions.find(s=>s.id===req.params.id);
  if (!sub) return res.status(404).send('not found');
  const mode = req.query.netdisk || sub.netdiskMode || 'local';
  const format = req.query.format || sub.format || 'tvbox';
  const sources = db.data.sources.filter(s => sub.sources.includes(s.id));
  const sites = sources.map((s)=>({ key: s.id, name: s.name, type: s.type==='py'?4:3, api: `${req.protocol}://${req.get('host')}/spider/${s.id}`, searchable:1, quickSearch:1, filterable:1, ext:'' }));
  res.json({ sites, lives: (db.data.lives||[]).map(l=>({name:l.name,type:l.type||0,url:l.url,playerType:1})), parses: (db.data.parses||[]).map(p=>({name:p.name,type:p.type||0,url:p.url})), spider:'', warningText: `欢迎使用xiaoqibox 生成的 ${String(format).toUpperCase()} 接口`, netdiskMode: mode, ok: { version:'1.0', generated_by:'XiaoQiBox', format } });
});
app.all('/spider/:id', async (req,res) => {
  await db.read();
  const src = db.data.sources.find(s=>s.id===req.params.id);
  if (!src) return res.status(404).json({error:'not found'});
  if (src.type === 'py') return res.json({ list: [{ vod_id: 'py-demo', vod_name: src.name, vod_remarks: 'Python' }] });
  try {
    const sandbox = {console:{log:()=>{}}, module:{exports:{}}, exports:{}, setTimeout, clearTimeout, Buffer};
    vm.createContext(sandbox); vm.runInContext(src.code, sandbox, {timeout:8000});
    const fn = sandbox.module.exports.home || sandbox.module.exports.search || sandbox.home || sandbox.search;
    if (typeof fn === 'function') { const result = await fn(req.query.wd || ''); if (result) return res.json(result); }
  } catch(e) {}
  res.json({list:[{vod_id:'demo', vod_name: src.name, vod_remarks:'XiaoQiBox'}]});
});

initDB().then(() => {
  app.listen(PORT, '0.0.0.0', () => console.log('欢迎使用xiaoqibox http://0.0.0.0:' + PORT));
});
