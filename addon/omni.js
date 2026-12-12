// 通过 OmniBox 自身 API 写入数据，保证爬虫/直播在 OmniBox 原生界面里直接可见可用
const axios = require('axios');

const BASE = process.env.OMNIBOX_API || 'http://127.0.0.1:7023';

async function api(method, urlPath, data) {
  const r = await axios({ method, url: BASE + urlPath, data, timeout: 60000, validateStatus: () => true });
  if (r.status >= 400) throw new Error(`OmniBox API ${r.status}: ${JSON.stringify(r.data).slice(0, 200)}`);
  const j = r.data;
  if (j && j.success === false) throw new Error(j.message || 'OmniBox API 失败');
  return j?.data ?? j;
}

// 创建一个爬虫源并写入脚本。OmniBox 约定：type=js / type=python 才会生成对应 index.js/index.py
async function createSpider(name, code, opts = {}) {
  const isPy = !!opts.isPy;
  const created = await api('POST', '/api/spider-source', {
    name,
    type: isPy ? 'python' : 'js',
    language: isPy ? 'python' : 'javascript',
    tags: opts.tags || null,
    remark: opts.remark || ''
  });
  const id = created.id;
  await api('PUT', `/api/spider-source/${id}/script`, { content: code });
  if (opts.isHome) {
    await api('PUT', `/api/spider-source/${id}`, {
      name, type: isPy ? 'python' : 'js', language: isPy ? 'python' : 'javascript',
      isHomeNav: 1
    });
  }
  return { id, name, type: isPy ? 'python' : 'js' };
}

async function listSpiders() {
  const d = await api('GET', '/api/spider-source');
  return d?.list || [];
}

async function deleteSpider(id) { return api('DELETE', `/api/spider-source/${id}`); }

async function addIptv(name, url, content) {
  return api('POST', '/api/iptv', { name, url: url || '', content, type: 'm3u', isActive: 1 });
}

module.exports = { api, createSpider, listSpiders, deleteSpider, addIptv, BASE };
