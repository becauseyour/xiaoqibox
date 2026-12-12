package spider

// sdkJS 是为爬虫脚本注入的 omnibox_sdk 兼容层（Node）。
//
// 原版 OmniBox 的 sdk 会把 log/setCache/getCache/upsertMedia 这类调用回打到
// OmniBox 自己的后端 API（localhost:7023）。本项目没有那个后端，所以这里给出
// 一个等价的本地实现：log 写 stderr，缓存写进程内 Map，刮削类接口返回空，
// 让绝大多数「只依赖 request / log」的爬虫原样能跑。
const sdkJS = `"use strict";
const http = require("http");
const https = require("https");
const zlib = require("zlib");
const { URL } = require("url");

let _ctx = null;
const _cache = new Map();

function setRequestContext(ctx) { _ctx = ctx || null; }
function getRequestContext() { return _ctx; }

function request(url, options) {
  options = options || {};
  return new Promise(function (resolve, reject) {
    let u;
    try { u = new URL(url); } catch (e) { return reject(e); }
    const mod = u.protocol === "https:" ? https : http;
    const headers = Object.assign({ "User-Agent": "Mozilla/5.0" }, options.headers || {});
    let body = options.body;
    if (body && typeof body !== "string") {
      body = JSON.stringify(body);
      if (!headers["Content-Type"]) headers["Content-Type"] = "application/json";
    }
    const req = mod.request({
      hostname: u.hostname,
      port: u.port || (u.protocol === "https:" ? 443 : 80),
      path: u.pathname + u.search,
      method: (options.method || "GET").toUpperCase(),
      headers: headers,
    }, function (res) {
      let stream = res;
      const enc = res.headers["content-encoding"];
      if (enc === "gzip") stream = res.pipe(zlib.createGunzip());
      else if (enc === "deflate") stream = res.pipe(zlib.createInflate());
      else if (enc === "br") stream = res.pipe(zlib.createBrotliDecompress());
      const chunks = [];
      stream.on("data", function (c) { chunks.push(c); });
      stream.on("end", function () {
        resolve({
          statusCode: res.statusCode,
          headers: res.headers,
          body: Buffer.concat(chunks).toString("utf8"),
        });
      });
      stream.on("error", reject);
    });
    req.on("error", reject);
    if (body) req.write(body);
    req.end();
  });
}

async function log(level, message) {
  process.stderr.write("[" + (level || "info") + "] " + message + "\n");
}

module.exports = {
  setRequestContext: setRequestContext,
  getRequestContext: getRequestContext,
  request: request,
  log: log,
  // —— 以下接口在原版里要回打 OmniBox 后端，这里给等价或空实现 ——
  getSourceFavoriteTags: async function () { return []; },
  getSourceCategoryData: async function () { return { list: [], total: 0, pageCount: 0 }; },
  getDriveFileList: async function () { return { files: [], total: 0, has_more: false }; },
  getDriveVideoPlayInfo: async function () { return { url: "", header: {}, danmaku: [] }; },
  getDriveFileRawUrl: async function () { return { url: "" }; },
  getDriveShareInfo: async function () { return {}; },
  sniffVideo: async function () { throw new Error("当前运行时不支持视频嗅探"); },
  processScraping: async function () { return null; },
  processDriveScraping: async function () { return null; },
  getScrapeMetadata: async function () { return { scrapeData: null, videoMappings: null }; },
  getDriveMetadata: async function () { return { scrapeData: null, videoMappings: null }; },
  getDanmakuByFileName: async function () { return []; },
  getDriveInfoByShareURL: async function () { return { driveType: "others", displayName: "", iconPath: "", iconUrl: "" }; },
  getVideoMediaInfo: async function () { return {}; },
  getCache: async function (k) {
    const it = _cache.get(k);
    if (!it) return null;
    if (it.exp && Date.now() > it.exp) { _cache.delete(k); return null; }
    return it.v;
  },
  setCache: async function (k, v, ex) {
    _cache.set(k, { v: v, exp: ex ? Date.now() + ex * 1000 : 0 });
    return "OK";
  },
  deleteCache: async function (k) { return _cache.delete(k) ? 1 : 0; },
  upsertMediaItems: async function () { return 0; },
  listMediaItems: async function () { return { list: [], total: 0, page: 1, pageSize: 0 }; },
  getMediaItem: async function () { return null; },
};
`

// runnerJS 与 OmniBox 的 spider_runner.js 协议一致：
// stdin 读 {method, params, context}，stdout 写 {success, data, error}。
const runnerJS = `"use strict";
const OmniBox = require("omnibox_sdk");

function run(handlers) {
  let input = "";
  process.stdin.setEncoding("utf8");
  process.stdin.on("data", function (c) { input += c; });
  process.stdin.on("end", async function () {
    let req;
    try {
      req = JSON.parse(input);
    } catch (e) {
      process.stdout.write(JSON.stringify({ success: false, data: null, error: "请求不是合法 JSON" }));
      return;
    }
    const method = req.method;
    const params = req.params || {};
    const context = req.context || {};
    if (typeof OmniBox.setRequestContext === "function") OmniBox.setRequestContext(context);
    const handler = handlers ? handlers[method] : null;
    if (typeof handler !== "function") {
      process.stdout.write(JSON.stringify({
        success: false, data: null,
        error: method ? ("脚本未实现方法: " + method) : "缺少 method",
      }));
      return;
    }
    try {
      const data = await handler(params, context);
      process.stdout.write(JSON.stringify({ success: true, data: data === undefined ? null : data, error: null }));
    } catch (e) {
      process.stdout.write(JSON.stringify({ success: false, data: null, error: (e && e.message) || String(e) }));
    }
  });
}

module.exports = { run: run };
`
