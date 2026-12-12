// 单端口反向代理：把 OmniBox 原生界面/API 透明转发到 7023
// 用 Node 内置 http/net 实现，零新增依赖。HTTP 与 WebSocket(upgrade) 都支持。
const http = require('http');
const net = require('net');

const TARGET_HOST = '127.0.0.1';
const TARGET_PORT = Number(process.env.OMNIBOX_PORT || 7023);

// 转发普通 HTTP 请求（含 SSE 流式响应）
function httpProxy(req, res) {
  const headers = { ...req.headers };
  // 让后端知道真实客户端，同时保留原始 host（OmniBox 不挑 host）
  headers.host = `${TARGET_HOST}:${TARGET_PORT}`;
  delete headers['content-length']; // 交给 Node 按实际 body 重新计算

  const upstream = http.request(
    { host: TARGET_HOST, port: TARGET_PORT, method: req.method, path: req.url, headers },
    upRes => {
      res.writeHead(upRes.statusCode || 502, upRes.headers);
      upRes.on('data', chunk => {
        if (!res.write(chunk)) upRes.pause();
      });
      upRes.on('end', () => res.end());
      upRes.on('error', () => { try { res.end(); } catch (_) {} });
      res.on('drain', () => upRes.resume());
    }
  );
  upstream.on('error', err => {
    if (!res.headersSent) {
      res.writeHead(502, { 'Content-Type': 'application/json; charset=utf-8' });
    }
    try { res.end(JSON.stringify({ error: 'OmniBox 后端不可用: ' + err.message })); } catch (_) {}
  });
  req.on('data', chunk => {
    if (!upstream.write(chunk)) req.pause();
  });
  req.on('end', () => upstream.end());
  req.on('error', () => { try { upstream.destroy(); } catch (_) {} });
  upstream.on('drain', () => req.resume());
}

// 转发 WebSocket upgrade（OmniBox 前端用到 WS）
function attachWsProxy(server) {
  server.on('upgrade', (req, clientSocket, head) => {
    const upstream = net.connect(TARGET_PORT, TARGET_HOST, () => {
      let raw = `${req.method} ${req.url} HTTP/${req.httpVersion}\r\n`;
      for (let i = 0; i < req.rawHeaders.length; i += 2) {
        raw += `${req.rawHeaders[i]}: ${req.rawHeaders[i + 1]}\r\n`;
      }
      raw += '\r\n';
      upstream.write(raw);
      if (head && head.length) upstream.write(head);
      clientSocket.pipe(upstream);
      upstream.pipe(clientSocket);
    });
    upstream.on('error', () => { try { clientSocket.destroy(); } catch (_) {} });
    clientSocket.on('error', () => { try { upstream.destroy(); } catch (_) {} });
  });
}

module.exports = { httpProxy, attachWsProxy, TARGET_PORT };
