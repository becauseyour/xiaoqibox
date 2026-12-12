package spider

// sdkPY 是 omnibox_sdk 的 Python 兼容层。
// 原版要回打 OmniBox 后端，这里换成等价本地实现，脚本里的 await OmniBox.xxx 照常能用。
const sdkPY = `# -*- coding: utf-8 -*-
"""omnibox_sdk 兼容实现（小七影视内置爬虫运行时）"""

import json
import time
import urllib.error
import urllib.parse
import urllib.request

_ctx = None
_cache = {}


def setRequestContext(ctx):
    global _ctx
    _ctx = ctx if ctx is not None else None


def getRequestContext():
    return _ctx


def request(url, options=None):
    """同步 HTTP 请求，返回 {statusCode, headers, body}。

    OmniBox 的 Python SDK 里这个方法名是 request（脚本里用 await OmniBox.request），
    所以这里保持同步实现 + 在 OmniBox 上调成 async 包装。
    """
    options = options or {}
    method = (options.get("method") or "GET").upper()
    headers = dict(options.get("headers") or {})
    headers.setdefault("User-Agent", "Mozilla/5.0")
    body = options.get("body")
    data = None
    if body is not None:
        if isinstance(body, (dict, list)):
            data = json.dumps(body).encode("utf-8")
            headers.setdefault("Content-Type", "application/json")
        elif isinstance(body, str):
            data = body.encode("utf-8")
        else:
            data = body
    req = urllib.request.Request(url, data=data, method=method)
    for k, v in headers.items():
        req.add_header(k, v)
    try:
        with urllib.request.urlopen(req, timeout=20) as resp:
            raw = resp.read()
            enc = resp.headers.get("Content-Encoding", "")
            if enc == "gzip":
                import gzip
                raw = gzip.decompress(raw)
            elif enc == "deflate":
                import zlib
                raw = zlib.decompress(raw, -zlib.MAX_WBITS)
            charset = resp.headers.get_content_charset() or "utf-8"
            return {
                "statusCode": resp.getcode(),
                "headers": dict(resp.headers),
                "body": raw.decode(charset, errors="replace"),
            }
    except urllib.error.HTTPError as e:
        return {"statusCode": e.code, "headers": dict(e.headers or {}),
                "body": e.read().decode("utf-8", errors="replace") if e.fp else ""}


class _C:
    """缓存容器，语义对齐 Redis GET/SET EX。"""


def _get_cache(key):
    it = _cache.get(key)
    if not it:
        return None
    v, exp = it
    if exp and time.time() > exp:
        _cache.pop(key, None)
        return None
    return v


def _set_cache(key, value, ex_seconds=None):
    exp = time.time() + ex_seconds if ex_seconds else 0
    _cache[key] = (value, exp)
    return "OK"


class OmniBox:
    """与 OmniBox Python SDK 同名同签名的静态方法。"""

    @staticmethod
    def setRequestContext(ctx):
        setRequestContext(ctx)

    @staticmethod
    def getRequestContext():
        return getRequestContext()

    @staticmethod
    async def request(url, options=None):
        return globals()["request"](url, options)

    @staticmethod
    async def log(level, message):
        import sys
        sys.stderr.write("[%s] %s\n" % (level or "info", message))
        sys.stderr.flush()

    @staticmethod
    async def getSourceFavoriteTags():
        return []

    @staticmethod
    async def getSourceCategoryData(category_type, page=1, page_size=20):
        return {"list": [], "total": 0, "pageCount": 0}

    @staticmethod
    async def getDriveFileList(share_url, pdir_fid="0"):
        return {"files": [], "total": 0, "has_more": False}

    @staticmethod
    async def getDriveVideoPlayInfo(*args, **kwargs):
        return {"url": "", "header": {}, "danmaku": []}

    @staticmethod
    async def getDriveFileRawUrl(share_url, fid):
        return {"url": ""}

    @staticmethod
    async def getDriveShareInfo(share_url):
        return {}

    @staticmethod
    async def sniffVideo(url, headers=None):
        raise Exception("当前运行时不支持视频嗅探")

    @staticmethod
    async def processScraping(*args, **kwargs):
        return None

    @staticmethod
    async def processDriveScraping(*args, **kwargs):
        return None

    @staticmethod
    async def getScrapeMetadata(video_id):
        return {"scrapeData": None, "videoMappings": None}

    @staticmethod
    async def getDriveMetadata(share_url):
        return {"scrapeData": None, "videoMappings": None}

    @staticmethod
    async def getDanmakuByFileName(file_name):
        return []

    @staticmethod
    async def getDriveInfoByShareURL(share_url):
        return {"driveType": "others", "displayName": "", "iconPath": "", "iconUrl": ""}

    @staticmethod
    async def getVideoMediaInfo(play_url, headers=None):
        return {}

    @staticmethod
    async def getCache(key):
        return _get_cache(key)

    @staticmethod
    async def setCache(key, value, ex_seconds=None):
        return _set_cache(key, value, ex_seconds)

    @staticmethod
    async def deleteCache(key):
        return 1 if _cache.pop(key, None) is not None else 0

    @staticmethod
    async def upsertMediaItems(items):
        return 0

    @staticmethod
    async def listMediaItems(options=None):
        return {"list": [], "total": 0, "page": 1, "pageSize": 0}

    @staticmethod
    async def getMediaItem(item_id):
        return None
`

// runnerPY 与 OmniBox 的 spider_runner.py 协议一致。
const runnerPY = `# -*- coding: utf-8 -*-
"""spider_runner：从 stdin 读请求，按 method 分发到脚本 handler，结果写 stdout。"""

import asyncio
import io
import json
import sys

from omnibox_sdk import OmniBox

if hasattr(sys.stdout, "buffer"):
    sys.stdout = io.TextIOWrapper(sys.stdout.buffer, encoding="utf-8")
if hasattr(sys.stderr, "buffer"):
    sys.stderr = io.TextIOWrapper(sys.stderr.buffer, encoding="utf-8")


def run(handlers):
    try:
        if hasattr(sys.stdin, "buffer"):
            raw = sys.stdin.buffer.read().decode("utf-8", errors="replace")
        else:
            raw = sys.stdin.read()
        req = json.loads(raw)
    except Exception as e:
        print(json.dumps({"success": False, "data": None, "error": "请求解析失败: %s" % e},
                         ensure_ascii=False))
        return

    method = req.get("method")
    params = req.get("params") or {}
    context = req.get("context") or {}

    try:
        OmniBox.setRequestContext(context)
    except Exception:
        pass

    handler = handlers.get(method) if handlers else None
    if not handler or not callable(handler):
        print(json.dumps({
            "success": False, "data": None,
            "error": ("脚本未实现方法: %s" % method) if method else "缺少 method",
        }, ensure_ascii=False))
        return

    try:
        result = handler(params, context)
        if asyncio.iscoroutine(result):
            result = asyncio.run(result)
        print(json.dumps({"success": True, "data": result, "error": None},
                         ensure_ascii=False))
    except Exception as e:
        print(json.dumps({"success": False, "data": None, "error": str(e)},
                         ensure_ascii=False))
`
