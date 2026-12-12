#!/usr/bin/env python3
"""小七直播：启动时拉取公开直播源，分组后写入 OmniBox IPTV，实现部署即用。

设计：
- 只在首次部署（IPTV 列表为空）时写入，数据持久化在 /data，重启不重复、不覆盖用户改动。
- 用 OmniBox 原生 API 写入（首次无密码时无需 token；若已设密码且 IPTV 非空则跳过）。
- M3U 文件落到静态目录 assets/，播放列表用「绝对 URL」交给 IPTV：OmniBox 后端
  是 Go 程序，会拿 url 字段直接发 HTTP 请求，相对路径会报 unsupported protocol scheme ""。
  默认用回环地址 http://127.0.0.1:<port>（容器内后端拉自己，零配置即可用）；
  反向代理/外部访问场景可用 XQ_PUBLIC_BASE 覆盖。
- 兼容旧版：把历史写入的相对路径 url 自动迁移为绝对 URL。
- 纯标准库实现，零新增依赖。

用法: python3 xq-live-init.py <api_base> <static_assets_dir>
"""
import json
import os
import re
import sys
import time
import urllib.parse
import urllib.request

API = (sys.argv[1] if len(sys.argv) > 1 else 'http://127.0.0.1:7812').rstrip('/')
ASSETS = sys.argv[2] if len(sys.argv) > 2 else '/app/static/assets'
# 播放列表基址：默认回环地址（后端在容器内拉自己，零配置）；可外部覆盖
PUBLIC_BASE = (os.environ.get('XQ_PUBLIC_BASE') or API).rstrip('/')

# 多源聚合：主源频道全（1300+），补充源提供海外/港澳台/特色频道，逐个兜底
SOURCES = [
    'https://raw.githubusercontent.com/zbefine/iptv/main/iptv.m3u',
    'https://raw.githubusercontent.com/Kimentanm/aptv/master/m3u/iptv.m3u',
    'https://testingcf.jsdelivr.net/gh/YueChan/Live@main/IPTV.m3u',
    'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u',
    'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u',
]

# 大类分组规则（按频道名/原分组归类）
PROVINCES = ('北京|上海|天津|重庆|河北|山西|辽宁|吉林|黑龙江|江苏|浙江|安徽|福建|'
             '江西|山东|河南|湖北|湖南|广东|海南|四川|贵州|云南|陕西|甘肃|青海|'
             '内蒙古|广西|西藏|宁夏|新疆')


def big_group(name, orig):
    s = (name or '') + ' ' + (orig or '')
    # 港澳台单列
    if re.search(r'香港|港澳|澳门|台湾|港台', s):
        return '港澳台'
    # 央视（含 CCTV 编号）
    if re.search(r'CCTV|央视|中央', s, re.I):
        return '体育' if re.search(r'CCTV-?5|体育', s, re.I) and not re.search(r'CCTV-?(1|2|3|4|6|7|8|9)\b', s, re.I) else '央视'
    # 体育
    if re.search(r'体育|运动|NBA|足球|篮球|体坛', s, re.I):
        return '体育'
    # 真正的省级卫视（名字里带"卫视"）
    if re.search(r'卫视', s):
        return '卫视'
    # 地方台（省份名，来自主源的 group-title）
    if re.search(PROVINCES, s):
        return '地方'
    # 影视特色
    if re.search(r'电影|剧场|综艺|少儿|动画|纪录片|影视|电视剧|动漫|戏曲|音乐|新TV|NewTV', s, re.I):
        return '影视特色'
    # 海外
    if re.search(r'国际|海外|BBC|CNN|NHK|Disc|国家地理|韩剧|日剧|外语|TVB|数码', s, re.I):
        return '海外'
    return '其他'


def fetch(url, timeout=20):
    req = urllib.request.Request(url, headers={'User-Agent': 'XiaoQiBox-Live/1.0'})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return r.read().decode('utf-8', 'replace')


def parse_m3u(text):
    out = []
    cur = None
    for line in text.splitlines():
        line = line.strip()
        if line.startswith('#EXTINF:'):
            nm = re.search(r',([^,]*)$', line)
            gm = re.search(r'group-title="([^"]*)"', line, re.I)
            cur = {
                'name': (nm.group(1).strip() if nm else ''),
                'orig': (gm.group(1) if gm else '')
            }
        elif line and not line.startswith('#') and cur and re.match(r'^https?://', line):
            out.append({'name': cur['name'], 'orig': cur['orig'], 'url': line})
            cur = None
    return out


def api(method, path, data=None, timeout=30):
    body = json.dumps(data).encode('utf-8') if data is not None else None
    req = urllib.request.Request(API + path, data=body, method=method,
                                 headers={'Content-Type': 'application/json'})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.loads(r.read().decode('utf-8', 'replace'))


def log(*a):
    print('[xq-live]', *a, flush=True)


def m3u_url(fname):
    """生成后端可直接拉取的绝对 URL（中文文件名做 percent-encode）。"""
    return '%s/assets/%s' % (PUBLIC_BASE, urllib.parse.quote(fname))


def iptv_payload(it, url):
    """构造 PUT /api/iptv/{id} 的完整表单，用于迁移旧数据。"""
    return {
        'name': it.get('name') or '',
        'url': url,
        'content': it.get('content') or '',
        'type': it.get('type') or 'm3u',
        'isActive': it.get('isActive', it.get('is_active', 1)),
        'isDefault': it.get('isDefault', it.get('is_default', 0)),
        'header': it.get('header') or '',
        'remark': it.get('remark') or '',
    }


def migrate_relative_urls():
    """把旧版写入的相对路径播放列表 URL 迁移为绝对 URL（只动小七直播自己的项）。"""
    try:
        r = api('GET', '/api/iptv?page=1&pageSize=500')
        items = (r.get('data') or {}).get('list', []) if r.get('success') else []
    except Exception as e:
        log('读取 IPTV 用于迁移失败（跳过迁移）:', e)
        return
    fixed = 0
    for it in items:
        name = it.get('name') or ''
        url = it.get('url') or ''
        if name.startswith('小七直播-') and url.startswith('/') and not url.startswith('//'):
            new_url = PUBLIC_BASE + urllib.parse.quote(url)
            try:
                api('PUT', '/api/iptv/%s' % it.get('id'), iptv_payload(it, new_url))
                fixed += 1
                log('迁移 URL: %s -> %s' % (name, new_url))
            except Exception as e:
                log('迁移失败 %s: %s' % (name, e))
    if fixed:
        log('已迁移 %d 条相对路径播放列表。' % fixed)


def main():
    # 0) 兼容旧版：先迁移相对路径 URL
    migrate_relative_urls()

    # 1) 已有 IPTV 数据则跳过（保护用户已设密码/已自定义的情况）
    try:
        r = api('GET', '/api/iptv?page=1&pageSize=5')
        items = (r.get('data') or {}).get('list', []) if r.get('success') else []
        if items:
            log('检测到已有 IPTV 数据（%d+ 条），跳过初始化以免覆盖。' % len(items))
            return
    except Exception as e:
        log('读取 IPTV 列表失败，仍尝试初始化:', e)

    # 2) 拉取并聚合
    seen = set()
    channels = []
    for src in SOURCES:
        try:
            txt = fetch(src)
            got = parse_m3u(txt)
            added = 0
            for ch in got:
                key = (ch['name'], ch['url'])
                if key in seen:
                    continue
                seen.add(key)
                channels.append(ch)
                added += 1
            log('源 %s → %d 频道（新增 %d）' % (src.split('/')[-1], len(got), added))
        except Exception as e:
            log('源不可用 %s: %s' % (src.split('/')[-1], e))
        if len(channels) >= 1500:
            break

    if not channels:
        log('未获取到任何频道，跳过。')
        return

    # 3) 按大类分组
    groups = {}
    for ch in channels:
        g = big_group(ch['name'], ch['orig'])
        groups.setdefault(g, []).append(ch)
    log('分组结果:', {k: len(v) for k, v in groups.items()})

    # 4) 生成 M3U 到 assets 并写入 IPTV（url 用绝对地址）
    os.makedirs(ASSETS, exist_ok=True)
    order = ['央视', '卫视', '地方', '港澳台', '体育', '影视特色', '海外', '其他']
    created = 0
    for g in order:
        chs = groups.get(g, [])
        if not chs:
            continue
        m3u = ['#EXTM3U']
        for c in chs[:300]:
            safe = c['name'].replace('"', '')
            m3u.append('#EXTINF:-1 group-title="%s",%s' % (g, safe))
            m3u.append(c['url'])
        fname = 'xq-live-%s.m3u' % g
        with open(os.path.join(ASSETS, fname), 'w', encoding='utf-8') as f:
            f.write('\n'.join(m3u) + '\n')
        payload = {
            'name': '小七直播-%s' % g,
            'url': m3u_url(fname),
            'content': '\n'.join(m3u) + '\n',
            'type': 'm3u',
            'isActive': 1,
        }
        try:
            resp = api('POST', '/api/iptv', payload)
            if resp.get('success'):
                created += 1
                log('写入 IPTV: 小七直播-%s (%d 频道, url=%s)' % (g, len(chs[:300]), payload['url']))
            else:
                log('写入失败 %s: %s' % (g, resp.get('message')))
        except Exception as e:
            log('写入 IPTV 失败 %s: %s' % (g, e))
        time.sleep(0.2)

    # 5) 把「央视」设为默认分组，打开 /tv 首先看到央视而不是杂项「其他」
    try:
        r = api('GET', '/api/iptv?page=1&pageSize=100')
        items = (r.get('data') or {}).get('list', []) if r.get('success') else []
        cctv = next((x for x in items if (x.get('name') or '') == '小七直播-央视'), None)
        if cctv:
            api('POST', '/api/iptv/%s/default' % cctv.get('id'))
            log('已设置默认分组: 小七直播-央视')
    except Exception as e:
        log('设置默认分组失败（不影响使用）:', e)

    log('完成，共写入 %d 个分组。' % created)


if __name__ == '__main__':
    main()
