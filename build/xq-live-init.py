#!/usr/bin/env python3
"""小七直播：拉取公开源 → 缓存 → 合并成一个多分组 M3U → 作为「一条」IPTV 源写入。

设计（对齐用户诉求）：
- 电视直播里只内置「一条」叫「小七直播」的 IPTV 源；这一个 M3U 文件里用
  group-title 分成「央视/卫视/地方/港澳台/体育/影视特色/海外/其他」多个分组，
  就像手动添加一条直播源、点进去有很多分组那样。
- 内置源固定存在（删了会被每日更新补回），但用户可以「不用」：在界面禁用后，
  每日更新保留其禁用状态，不重新启用。
- 参考 akiralereal/iptv 的「定时从仓库更新，拉不到用内置版本」：拉取结果缓存到
  持久化卷 /app/data/xq-live/，容器重建不丢；拉不到就读缓存降级，服务不中断。
- 用户手动添加的其它 IPTV 源一律保留（可选严格模式 XQ_LIVE_STRICT_CLEAN=1
  才强制只留小七）。纯标准库实现，零新增依赖。

用法: python3 xq-live-init.py <api_base> <static_assets_dir> [cache_dir]
"""
import datetime
import json
import os
import re
import sys
import time
import urllib.parse
import urllib.request

API = (sys.argv[1] if len(sys.argv) > 1 else 'http://127.0.0.1:7812').rstrip('/')
ASSETS = sys.argv[2] if len(sys.argv) > 2 else '/app/static/assets'
CACHE = sys.argv[3] if len(sys.argv) > 3 else '/app/data/xq-live'
# 播放列表基址：默认回环地址（后端在容器内拉自己，零配置）；反代/外部访问可覆盖
PUBLIC_BASE = (os.environ.get('XQ_PUBLIC_BASE') or API).rstrip('/')

# 鉴权 token：优先用 XQ_API_TOKEN；否则若提供 XQ_LIVE_PASSWORD，启动时自动登录换取
AUTH_TOKEN = os.environ.get('XQ_API_TOKEN', '').strip()

# 这条内置源的名字与 M3U 文件名
SOURCE_NAME = '小七直播'
M3U_FILENAME = 'xq-live.m3u'

# 多源聚合：akiralereal(每日自动更新) + 主源频道全(1300+) + 海外/港澳台/特色兜底
SOURCES = [
    'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u',
    'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u',
    'https://raw.githubusercontent.com/zbefine/iptv/main/iptv.m3u',
    'https://raw.githubusercontent.com/Kimentanm/aptv/master/m3u/iptv.m3u',
    'https://testingcf.jsdelivr.net/gh/YueChan/Live@main/IPTV.m3u',
]

MAX_PER_GROUP = 2000
GROUPS = ['央视', '卫视', '地方', '港澳台', '体育', '影视特色', '海外', '其他']
PROVINCES = ('北京|上海|天津|重庆|河北|山西|辽宁|吉林|黑龙江|江苏|浙江|安徽|福建|'
             '江西|山东|河南|湖北|湖南|广东|海南|四川|贵州|云南|陕西|甘肃|青海|'
             '内蒙古|广西|西藏|宁夏|新疆')


def log(*a):
    print('[xq-live]', *a, flush=True)


def big_group(name, orig):
    s = (name or '') + ' ' + (orig or '')
    if re.search(r'香港|港澳|澳门|台湾|港台', s):
        return '港澳台'
    if re.search(r'CCTV|央视|中央', s, re.I):
        return '体育' if re.search(r'CCTV-?5|体育', s, re.I) and not re.search(r'CCTV-?(1|2|3|4|6|7|8|9)\b', s, re.I) else '央视'
    if re.search(r'体育|运动|NBA|足球|篮球|体坛', s, re.I):
        return '体育'
    if re.search(r'卫视', s):
        return '卫视'
    if re.search(PROVINCES, s):
        return '地方'
    if re.search(r'电影|剧场|综艺|少儿|动画|纪录片|影视|电视剧|动漫|戏曲|音乐|新TV|NewTV', s, re.I):
        return '影视特色'
    if re.search(r'国际|海外|BBC|CNN|NHK|Disc|国家地理|韩剧|日剧|外语|TVB|数码', s, re.I):
        return '海外'
    return '其他'


def fetch(url, timeout=20):
    req = urllib.request.Request(url, headers={'User-Agent': 'XiaoQiBox-Live/1.0'})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return r.read().decode('utf-8', 'replace')


def parse_m3u(text):
    out, cur = [], None
    for line in text.splitlines():
        line = line.strip()
        if line.startswith('#EXTINF:'):
            nm = re.search(r',([^,]*)$', line)
            gm = re.search(r'group-title="([^"]*)"', line, re.I)
            cur = {'name': (nm.group(1).strip() if nm else ''),
                   'orig': (gm.group(1) if gm else '')}
        elif line and not line.startswith('#') and cur and re.match(r'^https?://', line):
            out.append({'name': cur['name'], 'orig': cur['orig'], 'url': line})
            cur = None
    return out


def api(method, path, data=None, timeout=30):
    body = json.dumps(data).encode('utf-8') if data is not None else None
    headers = {'Content-Type': 'application/json'}
    if AUTH_TOKEN:
        headers['Authorization'] = 'Bearer ' + AUTH_TOKEN
    req = urllib.request.Request(API + path, data=body, method=method, headers=headers)
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.loads(r.read().decode('utf-8', 'replace'))


def init_auth():
    """若提供了访问密码，自动登录换取 token，用于写 IPTV（设密码时必须）。"""
    global AUTH_TOKEN
    if AUTH_TOKEN:
        return
    password = os.environ.get('XQ_LIVE_PASSWORD', '').strip()
    if not password:
        return
    try:
        body = json.dumps({'password': password}).encode('utf-8')
        req = urllib.request.Request(API + '/api/auth/login', data=body, method='POST',
                                     headers={'Content-Type': 'application/json'})
        with urllib.request.urlopen(req, timeout=15) as r:
            d = json.loads(r.read().decode('utf-8', 'replace'))
        tok = ((d.get('data') or {}).get('token') if isinstance(d.get('data'), dict) else None)
        if tok:
            AUTH_TOKEN = tok
            log('已用 XQ_LIVE_PASSWORD 登录成功，获得 API 令牌')
        else:
            log('登录未返回 token: %s' % d.get('message'))
    except Exception as e:
        log('自动登录失败（将尝试无鉴权）: %s' % e)


def m3u_url(fname):
    return '%s/assets/%s' % (PUBLIC_BASE, urllib.parse.quote(fname))


def list_iptv(page_size=500):
    """返回 IPTV 列表；读取失败返回 None（区别于「成功但为空」的 []）。"""
    try:
        r = api('GET', '/api/iptv?page=1&pageSize=%d' % page_size)
        if not r.get('success'):
            log('读取 IPTV 列表返回失败: %s' % r.get('message'))
            return None
        return ((r.get('data') or {}).get('list') or [])
    except Exception as e:
        log('读取 IPTV 列表失败（HTTP 401 = 已设访问密码）: %s' % e)
        if not AUTH_TOKEN:
            log('  ⚠ 若「电视」里看不到内置分组，请设置环境变量 XQ_LIVE_PASSWORD=你的访问密码 '
                '（或 XQ_API_TOKEN），本脚本会自动登录写入 IPTV。')
        return None


# ---------- 缓存层 ----------
def cache_path():
    return os.path.join(CACHE, 'channels.json')


def load_cache():
    """读上次缓存的聚合频道（降级用）。"""
    try:
        with open(cache_path(), encoding='utf-8') as f:
            d = json.load(f)
        chans = d.get('channels') or []
        log('读取缓存成功：%d 频道（缓存时间 %s）' % (len(chans), d.get('fetched_at', '未知')))
        return chans
    except Exception as e:
        log('无可用缓存：%s' % e)
        return []


def save_cache(channels):
    os.makedirs(CACHE, exist_ok=True)
    data = {
        'fetched_at': datetime.datetime.now().isoformat(timespec='seconds'),
        'count': len(channels),
        'sources': SOURCES,
        'channels': channels,
    }
    tmp = cache_path() + '.tmp'
    with open(tmp, 'w', encoding='utf-8') as f:
        json.dump(data, f, ensure_ascii=False)
    os.replace(tmp, cache_path())
    log('缓存已更新：%d 频道 -> %s' % (len(channels), cache_path()))


def resolve_channels():
    """先拉新数据；任一源成功即覆盖缓存，全部失败或异常缩水则读缓存降级。"""
    seen, channels, ok = set(), [], 0

    def pull(src):
        got = parse_m3u(fetch(src))
        added = 0
        for ch in got:
            key = (ch['name'], ch['url'])
            if key in seen:
                continue
            seen.add(key)
            channels.append(ch)
            added += 1
        log('源 %s → %d 频道（新增 %d）' % (src.split('/')[-1], len(got), added))
        return len(got)

    for src in SOURCES:
        try:
            n = pull(src)
            if n == 0 and len(channels) < 500:
                log('源 %s 无数据且累计频道少，重试一次…' % src.split('/')[-1])
                time.sleep(1)
                try:
                    pull(src)
                except Exception as e:
                    log('源重试仍失败 %s: %s' % (src.split('/')[-1], e))
            ok += 1
        except Exception as e:
            log('源不可用 %s: %s' % (src.split('/')[-1], e))
            if len(channels) < 500:
                log('源 %s 异常且累计频道少，重试一次…' % src.split('/')[-1])
                time.sleep(1)
                try:
                    pull(src)
                except Exception as e2:
                    log('源重试仍失败 %s: %s' % (src.split('/')[-1], e2))
        if len(channels) >= 2000:
            break

    cached = load_cache()
    if channels and cached and len(channels) < len(cached) * 0.6:
        log('本次仅拉到 %d 频道，不足上次缓存 %d 的 60%%；判定为源站异常，保留缓存。'
            % (len(channels), len(cached)))
        return cached, False
    if channels:
        save_cache(channels)
        return channels, True
    log('所有源均未拉到数据，降级使用上次缓存。')
    return cached, False


# ---------- 写入层 ----------
def group_channels(channels):
    groups = {}
    for ch in channels:
        groups.setdefault(big_group(ch['name'], ch['orig']), []).append(ch)
    log('分组结果: %s' % {k: len(v) for k, v in groups.items()})
    return groups


def build_single_m3u(groups):
    """把所有分组写进一个 M3U，每个频道带 group-title，后端会解析成多个分组。"""
    m3u = ['#EXTM3U']
    total = 0
    for g in GROUPS:
        for c in groups.get(g, [])[:MAX_PER_GROUP]:
            safe = (c['name'] or '').replace('"', '')
            m3u.append('#EXTINF:-1 group-title="%s",%s' % (g, safe))
            m3u.append(c['url'])
            total += 1
    return '\n'.join(m3u) + '\n', total


def write_m3u_file(groups):
    """生成一个多分组 M3U，同时写静态目录（供后端拉取）和缓存目录（容器重建兜底）。"""
    os.makedirs(ASSETS, exist_ok=True)
    os.makedirs(CACHE, exist_ok=True)
    content, total = build_single_m3u(groups)
    for d in (ASSETS, CACHE):
        tmp = os.path.join(d, M3U_FILENAME + '.tmp')
        with open(tmp, 'w', encoding='utf-8') as f:
            f.write(content)
        os.replace(tmp, os.path.join(d, M3U_FILENAME))
    log('已写入单文件多分组 M3U: %s（%d 频道，%d 字节）'
        % (M3U_FILENAME, total, len(content.encode('utf-8'))))
    return content, total


def iptv_payload(name, url, content, base=None):
    """只传后端接受的字段；更新已有项时保留用户的启用/禁用状态。"""
    active = 1
    if base is not None:
        cur = base.get('isActive', base.get('is_active', 1))
        try:
            active = int(cur)
        except (TypeError, ValueError):
            active = 1
    return {'name': name, 'url': url, 'content': content, 'type': 'm3u', 'isActive': active}


def sync_iptv(content, total):
    """把「小七直播」作为一条 IPTV 源写入；存在则更新、不存在则新建。"""
    items = list_iptv()
    if items is None:
        log('无法读取 IPTV 列表，跳过数据库同步；直播源已通过 M3U 文件更新。')
        return

    # 严格模式：删除所有非「小七直播」的项（默认关闭）
    strict = os.environ.get('XQ_LIVE_STRICT_CLEAN', '').strip().lower() in ('1', 'true', 'yes')
    removed = 0
    if strict:
        for x in items:
            nm = x.get('name') or ''
            if nm != SOURCE_NAME:
                try:
                    api('DELETE', '/api/iptv', {'ids': [x.get('id')]})
                    removed += 1
                    log('[严格模式] 已移除 IPTV 源: %s' % nm)
                except Exception as e:
                    log('移除失败 %s: %s' % (nm, e))
        log('[严格模式] 已清理 %d 个其它 IPTV 源。' % removed)
    else:
        others = [x.get('name') for x in items if (x.get('name') or '') != SOURCE_NAME]
        if others:
            log('保留 %d 个用户手动添加的直播源: %s' % (len(others), ', '.join(others)))

    # 升级兼容：清掉旧版本写的 8 条「小七直播-XX」分组记录（现在合并成一条了）
    legacy = [x for x in items if (x.get('name') or '').startswith('小七直播-')]
    for x in legacy:
        try:
            api('DELETE', '/api/iptv', {'ids': [x.get('id')]})
            log('已清理旧版分组记录: %s' % x.get('name'))
        except Exception as e:
            log('清理旧版分组失败 %s: %s' % (x.get('name'), e))

    existing = next((x for x in items if (x.get('name') or '') == SOURCE_NAME), None)
    payload = iptv_payload(SOURCE_NAME, m3u_url(M3U_FILENAME), content, existing)
    try:
        if existing:
            api('PUT', '/api/iptv/%s' % existing.get('id'), payload)
            state = '更新（保留用户启用/禁用状态）'
        else:
            api('POST', '/api/iptv', payload)
            state = '新建'
        log('同步 IPTV: %s（%d 频道，%s）' % (SOURCE_NAME, total, state))
    except Exception as e:
        log('同步 IPTV 失败 %s: %s' % (SOURCE_NAME, e))

    log('IPTV 同步完成：内置源 1 条 / 移除 %d（严格模式）' % removed)


def main():
    log('=== 小七直播同步开始 %s ===' % datetime.datetime.now().isoformat(timespec='seconds'))
    init_auth()
    channels, fresh = resolve_channels()
    if not channels:
        log('无缓存也无新数据，本次跳过。')
        return
    groups = group_channels(channels)
    content, total = write_m3u_file(groups)
    try:
        sync_iptv(content, total)
    except Exception as e:
        log('IPTV 同步异常（直播文件仍可用）: %s' % e)
    log('=== 小七直播同步结束（%s）===' % ('在线更新' if fresh else '缓存降级'))


if __name__ == '__main__':
    main()
