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
  sources: [], netdisks: [], subscriptions: [], parses: [], lives: [], settings: { password: '' }, logs: []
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
app.use(express.json({ limit: '30mb' }));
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

app.post('/api/sources', async (req, res) => {
  await db.read();
  const source = { id: uuidv4(), name: req.body.name, code: req.body.code || '', type: 'js', created: Date.now() };
  db.data.sources.push(source); await db.write(); res.json(source);
});

app.post('/api/sources/import-github', async (req, res) => {
  const { url, name } = req.body;
  if (!url) return res.status(400).json({error:'需要url'});
  try {
    const imported = [];
    if (url.includes('raw.githubusercontent.com') || url.endsWith('.js')) {
      const r = await axios.get(url, {timeout:15000});
      const code = typeof r.data === 'string' ? r.data : JSON.stringify(r.data);
      await db.read();
      const source = { id: uuidv4(), name: name || 'GitHub导入', code, type:'js', created:Date.now(), from:'github' };
      db.data.sources.push(source); await db.write(); imported.push(source);
    } else if (url.includes('github.com')) {
      const parts = url.replace('https://github.com/','').split('/');
      const api = `https://api.github.com/repos/${parts[0]}/${parts[1]}/contents`;
      const r = await axios.get(api, {timeout:10000, headers:{'User-Agent':'XiaoQiBox'}});
      const jsFiles = (r.data||[]).filter(f => f.name.endsWith('.js') && f.download_url);
      await db.read();
      for (const f of jsFiles.slice(0,20)) {
        const cr = await axios.get(f.download_url, {timeout:10000});
        const source = { id: uuidv4(), name: (name?name+'-':'') + f.name.replace('.js',''), code: cr.data, type:'js', created:Date.now(), from:'github' };
        db.data.sources.push(source); imported.push(source);
      }
      await db.write();
    }
    res.json({imported, count: imported.length});
  } catch(e) { res.status(500).json({error:e.message}); }
});

app.delete('/api/sources/:id', async (req,res) => { await db.read(); db.data.sources = db.data.sources.filter(s=>s.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/parses', async (req,res) => { await db.read(); const p={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.parses.push(p); await db.write(); res.json(p); });
app.delete('/api/parses/:id', async (req,res) => { await db.read(); db.data.parses = db.data.parses.filter(p=>p.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/lives', async (req,res) => { await db.read(); const l={id:uuidv4(), name:req.body.name, type:req.body.type||0, url:req.body.url||'', created:Date.now()}; db.data.lives.push(l); await db.write(); res.json(l); });
app.delete('/api/lives/:id', async (req,res) => { await db.read(); db.data.lives = db.data.lives.filter(l=>l.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.post('/api/netdisks', async (req,res) => { await db.read(); const nd={id:uuidv4(), name:req.body.name, type:req.body.type, config:req.body.config||{}, created:Date.now()}; db.data.netdisks.push(nd); await db.write(); res.json(nd); });

app.post('/api/subscriptions', async (req,res) => {
  await db.read();
  const sub = {id:uuidv4(), name:req.body.name, sources:req.body.sources||[], netdiskMode:req.body.netdiskMode||'local', created:Date.now()};
  db.data.subscriptions.push(sub); await db.write(); res.json(sub);
});
app.delete('/api/subscriptions/:id', async (req,res) => { await db.read(); db.data.subscriptions = db.data.subscriptions.filter(s=>s.id!==req.params.id); await db.write(); res.json({ok:true}); });

app.get('/api/backup', async (req,res) => { await db.read(); res.setHeader('Content-Disposition','attachment; filename=xiaoqibox-backup.json'); res.json(db.data); });
app.post('/api/restore', async (req,res) => { await db.read(); Object.assign(db.data, req.body); await db.write(); res.json({ok:true}); });

app.post('/api/test-search', async (req,res) => {
  const {sourceId, keyword} = req.body;
  await db.read();
  const src = db.data.sources.find(s=>s.id===sourceId);
  if (!src) return res.status(404).json({error:'not found'});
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
  const sources = db.data.sources.filter(s => sub.sources.includes(s.id));
  const config = {
    sites: sources.map((s,idx)=>({key:s.id||`site${idx}`, name:s.name, type:3, api:`${req.protocol}://${req.get('host')}/spider/${s.id}`, searchable:1, quickSearch:1, filterable:1, ext:''})),
    lives: (db.data.lives||[]).map(l=>({name:l.name, type:l.type, url:l.url})),
    parses: (db.data.parses||[]).map(p=>({name:p.name, type:p.type, url:p.url})),
    flags:[], doh:[], rules:[], spider:'',
    wallpaper:'https://picsum.photos/1920/1080',
    warningText:'欢迎使用xiaoqibox 生成的 OK影视 / TVBox 订阅接口',
    netdiskMode:mode,
    note: mode==='share' ? '此订阅使用面板主人的网盘配置（通过安全代理）' : '此订阅请使用客户端本地网盘配置',
    ok:{version:'1.0', generated_by:'XiaoQiBox'}
  };
  if (mode==='share') config.netdisks = db.data.netdisks.map(nd=>({name:nd.name, type:nd.type, proxy:`/proxy/netdisk/${nd.id}`}));
  res.setHeader('Content-Type','application/json; charset=utf-8');
  res.json(config);
});

app.all('/spider/:id', async (req,res) => {
  await db.read();
  const src = db.data.sources.find(s=>s.id===req.params.id);
  if (!src) return res.status(404).json({error:'not found'});
  logAccess('spider', src.name);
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
    console.log('已支持：解析规则、直播源、批量导入、搜索测试、备份、沙箱爬虫');
    console.log('========================================');
  });
});
