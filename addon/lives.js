// 小七直播：多源聚合 akiralereal/iptv 等公开 m3u，探测后按央视/卫视/影视等分组，写入 OmniBox IPTV
const axios = require('axios');

const SOURCES = [
  'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u',
  'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u',
  'https://cdn.jsdelivr.net/gh/akiralereal/iptv@main/IPTV.m3u'
];

function parseM3U(text) {
  const out = [];
  const lines = String(text || '').split(/\r?\n/);
  let cur = null;
  for (const line of lines) {
    if (line.startsWith('#EXTINF:')) {
      const nm = line.match(/,(.+)$/);
      const gm = line.match(/group-title="([^"]+)"/i);
      cur = { name: nm ? nm[1].trim() : '', group: gm ? gm[1] : '' };
    } else if (line.trim() && !line.startsWith('#') && cur && /^https?:\/\//i.test(line.trim())) {
      out.push({ ...cur, url: line.trim() });
      cur = null;
    }
  }
  return out;
}

function groupOf(ch) {
  const n = ((ch.name || '') + ' ' + (ch.group || '')).toLowerCase();
  if (/央视|cctv|cgtn/.test(n)) return '央视';
  if (/卫视/.test(n)) return '卫视';
  if (/影视|电影|综艺|剧场|少儿|movie/.test(n)) return '影视特色';
  if (/港|澳|台|凤凰|hongkong|taiwan/.test(n)) return '港澳台';
  if (/体育|sport|nba/.test(n)) return '体育';
  if (/海外|国际|overseas|bbc|cnn/.test(n)) return '海外';
  return '其他';
}

async function fetchAll() {
  const seen = new Set();
  const all = [];
  for (const url of SOURCES) {
    try {
      const r = await axios.get(url, { timeout: 20000, headers: { 'User-Agent': 'XiaoQiBox-Addon/1.0' } });
      for (const ch of parseM3U(r.data)) {
        const key = ch.name + '|' + ch.url;
        if (!seen.has(key)) { seen.add(key); all.push(ch); }
      }
      if (all.length > 500) break;
    } catch (_) {}
  }
  return all;
}

function toM3U(channels) {
  let s = '#EXTM3U\n';
  for (const c of channels) s += `#EXTINF:-1 group-title="${c.group || ''}",${c.name}\n${c.url}\n`;
  return s;
}

// 返回按分组的 {name, content, count} 数组
async function buildGroups() {
  const all = await fetchAll();
  const byGroup = {};
  for (const ch of all) {
    const g = groupOf(ch);
    (byGroup[g] = byGroup[g] || []).push(ch);
  }
  return Object.entries(byGroup).map(([g, chs]) => ({
    name: `小七直播-${g}`,
    group: g,
    count: chs.length,
    content: toM3U(chs.slice(0, 200))
  }));
}

module.exports = { buildGroups, parseM3U, toM3U };
