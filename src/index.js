const express = require('express');
const cors = require('cors');
const path = require('path');
const fs = require('fs');
const { v4: uuidv4 } = require('uuid');
const { Low } = require('lowdb');
const { JSONFile } = require('lowdb/node');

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
app.use(express.json({ limit: '10mb' }));
app.use(express.static(path.join(__dirname, '../public')));

// 欢迎页
app.get('/', (req, res) => {
  res.sendFile(path.join(__dirname, '../public/index.html'));
});

// API: 获取所有数据
app.get('/api/data', async (req, res) => {
  await db.read();
  res.json(db.data);
});

// 源管理
app.post('/api/sources', async (req, res) => {
  await db.read();
  const source = { id: uuidv4(), name: req.body.name, code: req.body.code || '', type: 'js', created: Date.now() };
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

app.delete('/api/sources/:id', async (req, res) => {
  await db.read();
  db.data.sources = db.data.sources.filter(s => s.id !== req.params.id);
  await db.write();
  res.json({ ok: true });
});

// 网盘管理（仅个人使用）
app.post('/api/netdisks', async (req, res) => {
  await db.read();
  const nd = { id: uuidv4(), name: req.body.name, type: req.body.type, config: req.body.config || {}, created: Date.now() };
  db.data.netdisks.push(nd);
  await db.write();
  res.json(nd);
});

// 订阅管理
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

// 订阅接口生成 - 兼容 TVBox / OK影视
app.get('/sub/:id', async (req, res) => {
  await db.read();
  const sub = db.data.subscriptions.find(s => s.id === req.params.id);
  if (!sub) return res.status(404).send('Subscription not found');

  const mode = req.query.netdisk || sub.netdiskMode || 'local';
  const sources = db.data.sources.filter(s => sub.sources.includes(s.id));

  // 生成标准 TVBox / OK影视 配置（更完善）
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
    parses: [
      { name: "默认解析", type: 0, url: "" }
    ],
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
    ok: {
      version: "1.0",
      generated_by: "XiaoQiBox"
    }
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
  res.json({
    list: [{
      vod_id: 'demo',
      vod_name: `来自 ${src.name} 的示例资源`,
      vod_pic: '',
      vod_remarks: 'XiaoQiBox Demo'
    }]
  });
});

app.all('/proxy/netdisk/:id/*', async (req, res) => {
  res.json({ message: '网盘代理（仅共享模式，配置安全存储在面板）', id: req.params.id });
});

initDB().then(() => {
  app.listen(PORT, '0.0.0.0', () => {
    console.log('========================================');
    console.log('欢迎使用xiaoqibox');
    console.log(`面板地址: http://0.0.0.0:${PORT}`);
    console.log('全局依赖已预装，开箱即用');
    console.log('========================================');
  });
});
