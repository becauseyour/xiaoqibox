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
import concurrent.futures
import datetime
import json
import os
import re
import sys
import time
import urllib.error
import urllib.parse
import urllib.request

API = (sys.argv[1] if len(sys.argv) > 1 else 'http://127.0.0.1:7812').rstrip('/')
ASSETS = sys.argv[2] if len(sys.argv) > 2 else '/app/static/assets'
CACHE = sys.argv[3] if len(sys.argv) > 3 else '/app/data/xq-live'
# 播放列表基址：客户端（OK影视/TiviMate 等）要用「它自己能访问到的地址」去拉列表。
#   - 不配置时自动探测公网 IP（绝大多数场景零配置即可让外部 App 拉到）
#   - XQ_PUBLIC_BASE：单条基址；填域名则内外网通用（最省心）
#   - XQ_NET_BASES：多条基址（逗号分隔），一次生成「内网 + 公网」两条源，设备各选各的
#     例：XQ_NET_BASES=内网=http://192.168.1.100:7812,公网=http://1.2.3.4:7812
#   - XQ_PUBLIC_PORT：端口被 NAT 映射成别的值时用（默认取监听端口）
_PUBLIC_BASE = (os.environ.get('XQ_PUBLIC_BASE') or '').strip().rstrip('/')
_NET_BASES = (os.environ.get('XQ_NET_BASES') or '').strip()
PUBLIC_BASE = _PUBLIC_BASE or API

# 监听端口：从 API 里取（如 http://127.0.0.1:7812 -> 7812）
try:
    _LISTEN_PORT = str(urllib.parse.urlparse(API).port or 7812)
except Exception:
    _LISTEN_PORT = '7812'
PUBLIC_PORT = (os.environ.get('XQ_PUBLIC_PORT') or '').strip() or _LISTEN_PORT

# 公网 IP 探测服务（按顺序尝试，任一成功即用）：只取出口 IP，不传任何隐私数据
_IP_PROBES = [
    'https://api.ipify.org',
    'https://ipv4.icanhazip.com',
    'https://ifconfig.me/ip',
    'https://api.ip.sb/ip',
]


def detect_public_ip(timeout=4):
    """探测本机出口公网 IPv4。失败返回空串。"""
    for u in _IP_PROBES:
        try:
            req = urllib.request.Request(u, headers={'User-Agent': 'curl/8.0'})
            with urllib.request.urlopen(req, timeout=timeout) as r:
                ip = r.read(64).decode('utf-8', 'replace').strip()
            ip = ip.split()[0] if ip else ''
            if re.match(r'^\d{1,3}(\.\d{1,3}){3}$', ip) and not _PRIVATE_IP_RE.match(ip):
                return ip
        except Exception:
            continue
    return ''


def _parse_bases():
    """解析出要生成的所有基址：[(名字后缀, 基址)]。
    返回 None 表示用户没配置，需要走自动探测。"""
    out = []
    if _NET_BASES:
        for seg in _NET_BASES.split(','):
            seg = seg.strip()
            if not seg:
                continue
            if '=' in seg:
                label, base = seg.split('=', 1)
                out.append((label.strip(), base.strip().rstrip('/')))
            else:
                out.append(('', seg.rstrip('/')))
    elif _PUBLIC_BASE:
        out.append(('', _PUBLIC_BASE))
    else:
        return None
    # 去重，保持顺序
    seen, uniq = set(), []
    for label, base in out:
        if base and base not in seen:
            seen.add(base)
            uniq.append((label, base))
    return uniq


_BASES_CACHE = None


def get_bases():
    """惰性确定基址列表。未配置时自动探测公网 IP，探测失败才回退回环。"""
    global _BASES_CACHE
    if _BASES_CACHE is not None:
        return _BASES_CACHE
    parsed = _parse_bases()
    if parsed is None:
        ip = detect_public_ip()
        if ip:
            base = 'http://%s:%s' % (ip, PUBLIC_PORT)
            log('未配置基址，已自动探测公网 IP：%s' % ip)
            _BASES_CACHE = [('', base)]
        else:
            log('未配置基址且公网 IP 探测失败，暂用回环地址。'
                '若 OK影视 等外部客户端拉不到列表，请用 -e XQ_PUBLIC_BASE=http://你的公网IP:%s 指定。' % PUBLIC_PORT)
            _BASES_CACHE = [('', API)]
    else:
        _BASES_CACHE = parsed
    return _BASES_CACHE


# 兼容旧引用：首次访问时才真正解析/探测
NET_BASES = None

# 鉴权 token：优先用 XQ_API_TOKEN；否则若提供 XQ_LIVE_PASSWORD，启动时自动登录换取
AUTH_TOKEN = os.environ.get('XQ_API_TOKEN', '').strip()

# 这条内置源的名字与 M3U 文件名
SOURCE_NAME = '小七直播'
M3U_FILENAME = 'xq-live.m3u'

# 多源聚合：优先「公网高可达率」的域名型源。
# 实测(公网)：vbskycn 307/309 可达(99%)，含大量卫视/地方台/影视轮播；
# akira 主源(86%)+海外源(90%) 补充海外频道。
# 注意：CCTV-1/5/6 等主流频道的公开源几乎全是电信内网 IP(39.13x)，公网无法播放，
#       这是源本身的客观限制，故可播列表里可能不含这些频道（非本项目问题）。
# 其余失效线路由「真实可播放测速」阶段自动剔除。
SOURCES = [
    'https://raw.githubusercontent.com/vbskycn/iptv/master/tv/iptv4.m3u',
    'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV.m3u',
    'https://raw.githubusercontent.com/akiralereal/iptv/main/IPTV-overseas.m3u',
]

# 可选补充源（默认关闭）：设为 XQ_LIVE_EXTRA_SOURCES=1 开启。
# 这些源频道多但公网可达率低(zbefine 多为内网IP、aptv 约20%)，
# 开启后依赖测速阶段过滤，适合追求频道数量、能接受测速更久的场景。
EXTRA_SOURCES = [
    'https://raw.githubusercontent.com/zbefine/iptv/main/iptv.m3u',
    'https://raw.githubusercontent.com/Kimentanm/aptv/master/m3u/iptv.m3u',
]
if os.environ.get('XQ_LIVE_EXTRA_SOURCES', '0').strip() in ('1', 'true', 'yes'):
    SOURCES += EXTRA_SOURCES

MAX_PER_GROUP = 2000
GROUPS = ['央视', '卫视', '地方', '港澳台', '体育', '影视特色', '海外', '其他']
PROVINCES = ('北京|上海|天津|重庆|河北|山西|辽宁|吉林|黑龙江|江苏|浙江|安徽|福建|'
             '江西|山东|河南|湖北|湖南|广东|海南|四川|贵州|云南|陕西|甘肃|青海|'
             '内蒙古|广西|西藏|宁夏|新疆')

# ---------- 线路测速配置（同名频道只保留最快 N 条线路） ----------
def _env_int(name, default, lo, hi):
    try:
        return max(lo, min(hi, int(os.environ.get(name, default))))
    except (TypeError, ValueError):
        return default


def _env_float(name, default, lo, hi):
    try:
        return max(lo, min(hi, float(os.environ.get(name, default))))
    except (TypeError, ValueError):
        return default


SPEEDTEST_MODE = '--speedtest' in sys.argv
SPEEDTEST_ENABLED = os.environ.get('XQ_SPEEDTEST', '1').strip().lower() not in ('0', 'false', 'no')
SPEEDTEST_KEEP = _env_int('XQ_SPEEDTEST_KEEP', 2, 1, 10)          # 每个频道保留的最快线路数
SPEEDTEST_WORKERS = _env_int('XQ_SPEEDTEST_WORKERS', 24, 1, 64)   # 并发测速线程数
SPEEDTEST_TIMEOUT = _env_float('XQ_SPEEDTEST_TIMEOUT', 4, 1, 15)  # 单条线路超时（秒）
SPEEDTEST_TTL_H = _env_float('XQ_SPEEDTEST_TTL_HOURS', 24, 1, 168)  # 测速结果缓存有效期（小时）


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


def m3u_url(fname, base=None):
    """拼出某个基址下的播放列表地址；不传 base 时用默认基址。"""
    return '%s/assets/%s' % ((base or PUBLIC_BASE).rstrip('/'), urllib.parse.quote(fname))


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


# ---------- 线路测速层 ----------
# 缓存版本：判断标准升级后改此值，旧缓存自动失效重测
SPEEDTEST_CACHE_VER = 2


def speedtest_path():
    return os.path.join(CACHE, 'speedtest.json')


def load_speedtest():
    """读上次测速结果 {url: latency_ms}；含时间戳与版本，用于 TTL/版本判断。"""
    try:
        with open(speedtest_path(), encoding='utf-8') as f:
            d = json.load(f)
        if d.get('ver') != SPEEDTEST_CACHE_VER:
            log('测速缓存版本不匹配（旧 %s / 新 %s），将重新测速。'
                % (d.get('ver'), SPEEDTEST_CACHE_VER))
            return {}, ''
        return d.get('latency') or {}, d.get('tested_at', '')
    except Exception:
        return {}, ''


def save_speedtest(latency):
    os.makedirs(CACHE, exist_ok=True)
    data = {
        'ver': SPEEDTEST_CACHE_VER,
        'tested_at': datetime.datetime.now().isoformat(timespec='seconds'),
        'count': len(latency),
        'latency': latency,
    }
    tmp = speedtest_path() + '.tmp'
    with open(tmp, 'w', encoding='utf-8') as f:
        json.dump(data, f, ensure_ascii=False)
    os.replace(tmp, speedtest_path())
    log('测速结果已缓存：%d 条 -> %s' % (len(latency), speedtest_path()))


# 内网 / 保留地址 / 电信 IPTV 内网段（公网不可达，直接判失败，避免误判为"快"）
# 注：只匹配明确私有/保留段 + 电信 IPTV 专网段(39.13x/39.14x)，其余靠真实测速判定，
#     避免误伤公网可用的 39.x / 107.x 正常线路。
# 纯 IP 的内网/保留判断（用于公网 IP 探测结果的合理性校验，不带 scheme）
_PRIVATE_IP_RE = re.compile(
    r'^(?:'
    r'10\.|127\.|0\.|192\.168\.|169\.254\.'
    r'|172\.(?:1[6-9]|2\d|3[01])\.'
    r'|100\.(?:6[4-9]|[7-9]\d|1[01]\d|12[0-7])\.'   # 运营商级 NAT (CGNAT) 100.64/10
    r')')

_PRIVATE_RE = re.compile(
    r'^https?://(?:'
    r'10\.|127\.|192\.168\.|169\.254\.|0\.0\.0\.0'          # 私有/回环/链路本地
    r'|172\.(?:1[6-9]|2\d|3[01])\.'                          # 172.16-31
    r'|39\.1[34][0-9]\.'                                     # 电信 IPTV 专网段 39.130-39.149
    r')', re.I)


def _is_playable_body(body, ctype):
    """粗略判断响应是不是「可播放」的直播内容。"""
    head = body[:512].lstrip().lower()
    if head.startswith(b'#extm3u'):          # 标准 m3u8 播放列表
        return True
    if b'#extinf' in body[:2048].lower():     # 片段信息
        return True
    if ctype and any(k in ctype.lower() for k in ('mpegurl', 'video/', 'octet-stream', 'mp2t')):
        return True                            # 直接返流
    return len(body) > 64 and not head.startswith(b'<')  # 有足够二进制、不是 HTML 错误页


def probe(url, timeout):
    """真实可播放检测：内网地址直接判废；需拿到 m3u8/媒体流首包才算成功。
    返回首包耗时（毫秒），失败返回 None。只读首包少量字节，不占带宽。"""
    if _PRIVATE_RE.match(url):
        return None
    t0 = time.monotonic()
    try:
        req = urllib.request.Request(url, headers={
            'User-Agent': 'Mozilla/5.0 (XiaoQiBox-Speedtest)',
            'Accept': '*/*',
        })
        with urllib.request.urlopen(req, timeout=timeout) as r:
            body = r.read(1024)
            ctype = r.headers.get('Content-Type', '')
        if not _is_playable_body(body, ctype):
            return None
        return int((time.monotonic() - t0) * 1000)
    except Exception:
        return None


def cache_is_fresh(tested_at):
    if not tested_at:
        return False
    try:
        t = datetime.datetime.fromisoformat(tested_at)
        return (datetime.datetime.now() - t).total_seconds() < SPEEDTEST_TTL_H * 3600
    except Exception:
        return False


def keep_fastest_lines(channels):
    """对所有频道做真实可播放检测：
    - 可播放线路按延迟排序；多线路频道只保留最快 SPEEDTEST_KEEP 条；
    - 确认不可播放的频道默认剔除（避免用户点开转圈）；
    - 安全阈值：若可播频道过少，判定为网络/鉴权限制，回退保留原列表。"""
    if not SPEEDTEST_ENABLED:
        log('线路测速已通过 XQ_SPEEDTEST=0 关闭，跳过精简。')
        return channels

    by_name = {}
    for ch in channels:
        by_name.setdefault(ch['name'], []).append(ch)

    all_urls = {c['url'] for c in channels}
    cached, tested_at = load_speedtest()
    fresh = cache_is_fresh(tested_at)
    if fresh:
        log('复用 %s 的测速缓存（TTL %gh）' % (tested_at, SPEEDTEST_TTL_H))
    else:
        cached = {}

    todo = [u for u in all_urls if u not in cached]
    if todo:
        log('真实可播放检测：%d 个频道 / %d 条线路待测（并发 %d，超时 %gs）'
            % (len(by_name), len(todo), SPEEDTEST_WORKERS, SPEEDTEST_TIMEOUT))
        with concurrent.futures.ThreadPoolExecutor(max_workers=SPEEDTEST_WORKERS) as ex:
            results = dict(zip(todo, ex.map(lambda u: probe(u, SPEEDTEST_TIMEOUT), todo)))
        for u, ms in results.items():
            cached[u] = ms  # None 记为不可播，TTL 内不再重复测
        save_speedtest(cached)

    keep_dead = os.environ.get('XQ_SPEEDTEST_KEEP_DEAD', '0').strip().lower() in ('1', 'true', 'yes')
    out = []
    alive_channels = 0
    dropped_channels = 0
    trimmed = 0
    for name, lines in by_name.items():
        alive = [c for c in lines if cached.get(c['url']) is not None]
        if alive:
            alive.sort(key=lambda c: cached[c['url']])
            kept = alive[:SPEEDTEST_KEEP]
            out.extend(kept)
            alive_channels += 1
            trimmed += len(lines) - len(kept)
        else:
            # 全部线路不可播
            if keep_dead:
                out.extend(lines[:SPEEDTEST_KEEP])
                trimmed += max(0, len(lines) - SPEEDTEST_KEEP)
            else:
                dropped_channels += 1

    # 安全阈值：可播频道太少 → 疑似网络出口/鉴权限制，回退保留原列表，避免页面空白
    if channels and alive_channels < max(3, int(len(by_name) * 0.15)):
        log('⚠ 仅 %d/%d 个频道可播（低于安全阈值），疑似网络/鉴权受限，回退保留原列表。'
            % (alive_channels, len(by_name)))
        return channels

    ok = sum(1 for u in all_urls if cached.get(u) is not None)
    log('可播放精简完成：%d -> %d 条线路，可播频道 %d，剔除不可播 %d 个频道，测速成功 %d/%d'
        % (len(channels), len(out), alive_channels, dropped_channels, ok, len(all_urls)))
    return out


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
    total_sources = len(SOURCES)
    # 防缩水只针对「源站异常抖动」：只有当有源失败、且新数据比旧缓存骤减时才保留旧缓存。
    # 如果所有源都成功，即使频道数变少（如切换到更精简的可靠源）也采用新数据。
    if channels and cached and ok < total_sources and len(channels) < len(cached) * 0.6:
        log('本次仅拉到 %d 频道（%d/%d 源成功），不足上次缓存 %d 的 60%%；判定为源站异常，保留缓存。'
            % (len(channels), ok, total_sources, len(cached)))
        return cached, False
    if channels:
        save_cache(channels)
        return channels, True
    log('所有源均未拉到数据，降级使用上次缓存。')
    return cached, False


# ---------- 写入层 ----------
def group_channels(channels):
    # 先剔除公网不可达的内网/保留地址线路：这类地址在任何公网客户端上都播不了，
    # 留着只会让用户点了转圈。剔除后若为空则回退，避免页面空白。
    kept, dropped = [], 0
    for ch in channels:
        if _PRIVATE_RE.match(ch.get('url', '')):
            dropped += 1
        else:
            kept.append(ch)
    if dropped:
        log('已剔除 %d 条内网/不可达线路（公网无法播放）' % dropped)
    if not kept and channels:
        log('⚠ 全部线路都是内网地址，回退保留原列表以免页面空白')
        kept = channels
    groups = {}
    for ch in kept:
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


def _is_omnibox_builtin(name):
    """判断是否为 OmniBox 原生直播源（名字含 omnibox，如「Omnibox直播」）。"""
    return 'omnibox' in (name or '').replace(' ', '').lower()


def sync_iptv(content, total):
    """把「小七直播」写入 IPTV 表：存在则更新、不存在则新建。
    配置了多条基址时按基址各写一条（内网/公网各一），否则只写一条。
    默认清理 OmniBox 原生自带直播源，避免电视/OK影视里出现多余条目。"""
    items = list_iptv()
    if items is None:
        log('无法读取 IPTV 列表，跳过数据库同步；直播源已通过 M3U 文件更新。')
        return

    # 本次要维护的源名集合（多基址时形如「小七直播(内网)」）
    targets = []
    for label, base in get_bases():
        nm = '%s(%s)' % (SOURCE_NAME, label) if label else SOURCE_NAME
        targets.append((nm, base))
    target_names = {nm for nm, _ in targets}

    # 判断某个名字是否本项目写的（含多基址后缀、旧版分组记录）
    def _is_ours(nm):
        return nm == SOURCE_NAME or nm.startswith(SOURCE_NAME + '(') or nm.startswith(SOURCE_NAME + '-')

    # 默认清理 OmniBox 原生直播源（如「Omnibox直播」）：它们不是我们的源，
    # 留着会和「小七直播」并列显示。可用 XQ_LIVE_DROP_OMNIBOX=0 关闭此行为。
    drop_omni = os.environ.get('XQ_LIVE_DROP_OMNIBOX', '1').strip().lower() not in ('0', 'false', 'no')
    if drop_omni:
        for x in items:
            nm = x.get('name') or ''
            if _is_omnibox_builtin(nm) and nm not in target_names:
                try:
                    api('DELETE', '/api/iptv', {'ids': [x.get('id')]})
                    log('已清理 OmniBox 原生直播源: %s' % nm)
                except Exception as e:
                    log('清理 OmniBox 原生源失败 %s: %s' % (nm, e))

    # 严格模式：删除所有非本项目维护的项（默认关闭）
    strict = os.environ.get('XQ_LIVE_STRICT_CLEAN', '').strip().lower() in ('1', 'true', 'yes')
    removed = 0
    if strict:
        for x in items:
            nm = x.get('name') or ''
            if nm not in target_names:
                try:
                    api('DELETE', '/api/iptv', {'ids': [x.get('id')]})
                    removed += 1
                    log('[严格模式] 已移除 IPTV 源: %s' % nm)
                except Exception as e:
                    log('移除失败 %s: %s' % (nm, e))
        log('[严格模式] 已清理 %d 个其它 IPTV 源。' % removed)
    else:
        # 只统计「真正属于用户」的源：排除本项目的历史条目（它们随后会被清理）
        others = [x.get('name') for x in items
                  if (x.get('name') or '') not in target_names
                  and not _is_omnibox_builtin(x.get('name'))
                  and not _is_ours(x.get('name') or '')]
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

    # 升级兼容：把「本项目之前写过、但本次不再需要」的条目清掉，避免越叠越多。
    # 覆盖两个方向：
    #   单基址(无后缀) -> 多基址(带后缀)：旧的无后缀要删
    #   多基址(带后缀) -> 单基址/自动探测：旧的「小七直播(内网)」等要删
    # 旧版分组记录（小七直播-XX）已在上面单独删除，这里跳过以免重复请求。
    for x in items:
        nm = x.get('name') or ''
        if nm.startswith(SOURCE_NAME + '-'):
            continue
        if _is_ours(nm) and nm not in target_names:
            try:
                api('DELETE', '/api/iptv', {'ids': [x.get('id')]})
                log('已清理不再使用的旧源: %s' % nm)
            except Exception as e:
                log('清理旧源失败 %s: %s' % (nm, e))

    # 按基址逐条写入/更新
    for nm, base in targets:
        url = m3u_url(M3U_FILENAME, base)
        existing = next((x for x in items if (x.get('name') or '') == nm), None)
        payload = iptv_payload(nm, url, content, existing)
        try:
            if existing:
                api('PUT', '/api/iptv/%s' % existing.get('id'), payload)
                state = '更新（保留启用/禁用状态）'
            else:
                api('POST', '/api/iptv', payload)
                state = '新建'
            log('同步 IPTV: %s -> %s（%d 频道，%s）' % (nm, url, total, state))
        except Exception as e:
            log('同步 IPTV 失败 %s: %s' % (nm, e))

    log('IPTV 同步完成：内置源 %d 条 / 移除 %d（严格模式）' % (len(targets), removed))


def sync_full():
    """主同步：拉源 -> 缓存 -> 全量 M3U -> 写 IPTV。快，保证部署即用。"""
    channels, fresh = resolve_channels()
    if not channels:
        log('无缓存也无新数据，本次跳过。')
        return False
    groups = group_channels(channels)
    content, total = write_m3u_file(groups)
    try:
        sync_iptv(content, total)
    except Exception as e:
        log('IPTV 同步异常（直播文件仍可用）: %s' % e)
    log('=== 小七直播同步结束（%s，%d 条线路）===' % ('在线更新' if fresh else '缓存降级', total))
    return True


def refine_speedtest():
    """测速精简：读缓存 -> 每频道测速保留最快 N 条 -> 覆盖 M3U -> 更新 IPTV 内容。"""
    channels = load_cache()
    if not channels:
        log('无缓存频道，跳过测速精简（请先完成一次主同步）。')
        return
    channels = keep_fastest_lines(channels)
    groups = group_channels(channels)
    content, total = write_m3u_file(groups)
    try:
        sync_iptv(content, total)
    except Exception as e:
        log('测速后 IPTV 内容更新异常（M3U 文件已生效）: %s' % e)
    log('=== 小七直播测速精简结束（%d 条线路）===' % total)


def check_bases():
    """启动自检：逐个请求每个基址的列表地址，把结果写进日志。
    这样部署后直接从日志就能看出「哪个地址客户端能拉、哪个拉不到」，不用猜。"""
    bases = get_bases()
    if not bases:
        return
    log('播放列表基址自检（客户端要用下面「可用」的那条地址订阅）：')
    for label, base in bases:
        url = m3u_url(M3U_FILENAME, base)
        tag = label or '默认'
        try:
            req = urllib.request.Request(url, headers={'User-Agent': 'XiaoQiBox-SelfCheck/1.0'})
            with urllib.request.urlopen(req, timeout=8) as r:
                r.read(1)  # 只读 1 字节确认能连通，不拉全量
                ok = r.status in (200, 206)
            log('  [%s] %s -> %s' % (tag, url, '可用' if ok else 'HTTP %s' % r.status))
        except Exception as e:
            # 回环地址失败最值得警惕：说明主程序还没起来或端口不对
            hint = '（容器内自检失败，请确认主程序已就绪）' if '127.0.0.1' in base or 'localhost' in base else \
                   '（此地址从容器内访问不通；若客户端在外网，需确认端口已放行/端口映射正确）'
            log('  [%s] %s -> 不通: %s %s' % (tag, url, type(e).__name__, hint))


def main():
    mode = '--speedtest' if SPEEDTEST_MODE else '同步'
    log('=== 小七直播%s开始 %s ===' % (mode, datetime.datetime.now().isoformat(timespec='seconds')))
    if not SPEEDTEST_MODE:
        check_bases()
    init_auth()
    if SPEEDTEST_MODE:
        refine_speedtest()
    else:
        sync_full()


if __name__ == '__main__':
    main()
