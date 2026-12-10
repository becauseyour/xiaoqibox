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
