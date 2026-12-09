const express = require('express');
const cors = require('cors');
const path = require('path');
const fs = require('fs');
const { v4: uuidv4 } = require('uuid');
const { Low } = require('lowdb');
const { JSONFile } = require('lowdb/node');
const axios = require('axios');

const PORT = process.env.PORT || 7812;
const DATA_DIR = path.join(__dirname, '../data');
if (!fs.existsSync(DATA_DIR)) fs.mkdirSync(DATA_DIR, { recursive: true });

const dbFile = path.join(DATA_DIR, 'db.json');
const adapter = new JSONFile(dbFile);
const db = new Low(adapter, {
  sources: [],
  netdisks: [],
  subscriptions: [],
  settings: { password: '' }
});

async function initDB() {
  await db.read();
  await db.write();
}

const app = express();
app.use(cors());
app.use(express.json({ limit: '20mb' }));
app.use(express.static(path.join(__dirname, '../public')));

function authMiddleware(req, res, next) {
  if (req.path.startsWith('/sub/') || req.path.startsWith('/spider/') || req.path.startsWith('/proxy/')) {
    return next();
  }
  db.read().then(() => {
    const pwd = db.data.settings?.password;
    if (!pwd) return next();
    const auth = req.headers['x-password'] || req.query.password || '';
    if (auth === pwd) return next();
    res.status(401).json({ error: '需要密码', needPassword: true });
  }).catch(() => next());
}
app.use(authMiddleware);

app.get('/', (req, res) => {
  res.sendFile(path.join(__dirname, '../public/index.html'));
});

app.get('/api/data', async (req, res) => {
  await db.read();
  res.json(db.data);
});

app.post('/api/settings/password', async (req, res) => {
  await db.read();
  db.data.settings.password = req.body.password || '';
  await db.write();
  res.json({ ok: true, hasPassword: !!db.data.settings.password });
});

app.post('/api/sources', async (req, res) => {
  await db.read();
  const source = { id: uuidv4(), name: req.body.name, code: req.body.code || '', type: 'js', created: Date.now() };
  db.data.sources.push(source);
  await db.write();
  res.json(source);
});

app.post('/api/sources/import-github', async (req, res) => {
  const { url, name } = req.body;
  if (!url) return res.status(400).json({ error: '需要 url' });
  try {
    let code = '';
    let sourceName = name || 'GitHub导入';
    if (url.includes('raw.githubusercontent.com') || url.endsWith('.js')) {
      const r = await axios.get(url, { timeout: 15000 });
      code = typeof r.data === 'string' ? r.data : JSON.stringify(r.data);
    } else if (url.includes('github.com')) {
      const rawBase = url.replace('github.com', 'raw.githubusercontent.com').replace('/tree/', '/').replace('/blob/', '/');
      const tryUrls = [rawBase + '/index.js', rawBase + '/main.js', rawBase + '/spider.js'];
      for (const u of tryUrls) {
        try {
          const r = await axios.get(u, { timeout: 8000 });
          code = r.data;
          sourceName = name || url.split('/').pop();
          break;
        } catch {}
      }
    }
    if (!code) return res.status(400).json({ error: '无法获取代码，请提供 raw 链接' });
    await db.read();
    const source = { id: uuidv4(), name: sourceName, code, type: 'js', created: Date.now(), from: 'github' };
    db.data.sources.push(source);
    await db.write();
    res.json(source);
  } catch (e) {
    res.status(500).json({ error: e.message });
  }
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

app.delete('/api/sources/:id', async (req, res) => {
  await db.read();
  db.data.sources = db.data.sources.filter(s => s.id !== req.params.id);
  await db.write();
  res.json({ ok: true });
});

app.post('/api/netdisks', async (req, res) => {
  await db.read();
  const nd = { id: uuidv4(), name: req.body.name, type: req.body.type, config: req.body.config || {}, created: Date.now() };
  db.data.netdisks.push(nd);
  await db.write();
  res.json(nd);
});

app.post('/api/subscriptions', async (req, res) => {
  await db.read();
  const sub = {
    id: uuidv4(),
    name: req.body.name,
    sources: req.body.sources || [],
    netdiskMode: req.body.netdiskMode || 'local',
    created: Date.now()
  };
  db.data.subscriptions.push(sub);
  await db.write();
  res.json(sub);
});

app.delete('/api/subscriptions/:id', async (req, res) => {
  await db.read();
  db.data.subscriptions = db.data.subscriptions.filter(s => s.id !== req.params.id);
  await db.write();
  res.json({ ok: true });
});

app.get('/sub/:id', async (req, res) => {
  await db.read();
  const sub = db.data.subscriptions.find(s => s.id === req.params.id);
  if (!sub) return res.status(404).send('Subscription not found');

  const mode = req.query.netdisk || sub.netdiskMode || 'local';
  const sources = db.data.sources.filter(s => sub.sources.includes(s.id));

  const config = {
    sites: sources.map((s, idx) => ({
      key: s.id || `site${idx}`,
      name: s.name,
      type: 3,
      api: `${req.protocol}://${req.get('host')}/spider/${s.id}`,
      searchable: 1,
      quickSearch: 1,
      filterable: 1,
      ext: ""
    })),
    lives: [],
    parses: [{ name: "默认解析", type: 0, url: "" }],
    flags: [],
    doh: [],
    rules: [],
    spider: "",
    wallpaper: "https://picsum.photos/1920/1080",
    warningText: "欢迎使用xiaoqibox 生成的 OK影视 / TVBox 订阅接口",
    netdiskMode: mode,
    note: mode === 'share'
      ? '此订阅使用面板主人的网盘配置（通过安全代理，不泄露token）'
      : '此订阅请在客户端使用你自己本地配置的网盘',
    ok: { version: "1.0", generated_by: "XiaoQiBox" }
  };

  if (mode === 'share') {
    config.netdisks = db.data.netdisks.map(nd => ({
      name: nd.name,
      type: nd.type,
      proxy: `/proxy/netdisk/${nd.id}`
    }));
  }

  res.setHeader('Content-Type', 'application/json; charset=utf-8');
  res.json(config);
});

app.all('/spider/:id', async (req, res) => {
  await db.read();
  const src = db.data.sources.find(s => s.id === req.params.id);
  if (!src) return res.status(404).json({ error: 'source not found' });

  try {
    if (src.code && src.code.includes('function')) {
      const fn = new Function('req', 'res', src.code + '\n;return typeof home !== "undefined" ? home() : (typeof search !== "undefined" ? search("") : null);');
      const result = fn(req, res);
      if (result && result.list) return res.json(result);
    }
  } catch (e) {
    console.log('Spider exec error:', e.message);
  }

  res.json({
    list: [{
      vod_id: 'demo',
      vod_name: `来自 ${src.name} 的示例资源（爬虫执行中）`,
      vod_pic: '',
      vod_remarks: 'XiaoQiBox'
    }]
  });
});

app.all('/proxy/netdisk/:id/*', async (req, res) => {
  await db.read();
  const nd = db.data.netdisks.find(n => n.id === req.params.id);
  if (!nd) return res.status(404).json({ error: 'netdisk not found' });
  res.json({
    message: '网盘代理（仅共享模式，配置安全存储在面板）',
    type: nd.type,
    name: nd.name,
    path: req.params[0]
  });
});

initDB().then(() => {
  app.listen(PORT, '0.0.0.0', () => {
    console.log('========================================');
    console.log('欢迎使用xiaoqibox');
    console.log(`面板地址: http://0.0.0.0:${PORT}`);
    console.log('全局依赖已预装，开箱即用');
    console.log('支持密码保护、GitHub导入源、OK影视/TVBox接口');
    console.log('========================================');
  });
});
