/* XiaoQiBox · 内置本地批量导入
 * 仅在爬虫源管理页显示一个浮动按钮，支持一次选择多个 .js/.py/.txt 文件，
 * 逐个调用原生 API 创建爬虫源并写入脚本。不依赖任何外部服务。
 */
(function () {
  'use strict';

  var ADMIN = (window.__XQ_ADMIN_PATH__ || 'admin').replace(/^\/+|\/+$/g, '');
  var SPIDER_PATH = '/' + ADMIN + '/spider-source';
  var btn = null;
  var panel = null;
  var lastPath = '';

  function css(text) {
    var s = document.createElement('style');
    s.textContent = text;
    document.head.appendChild(s);
  }

  css([
    '#xq-import-btn{position:fixed;right:22px;bottom:96px;z-index:2147483000;',
    'background:#ff6a00;color:#fff;border:0;border-radius:24px;padding:12px 20px;',
    'font-size:14px;font-weight:600;cursor:pointer;box-shadow:0 6px 18px rgba(255,106,0,.4);',
    'display:none;font-family:inherit;pointer-events:auto}',
    '#xq-import-btn:hover{background:#ff7d1a}',
    '#xq-import-panel{position:fixed;right:22px;bottom:150px;z-index:2147483001;width:340px;',
    'max-height:60vh;overflow:auto;background:var(--xq-panel-bg,#fff);color:var(--xq-panel-fg,#222);',
    'border:1px solid rgba(128,128,128,.3);border-radius:12px;padding:14px 16px;',
    'box-shadow:0 10px 32px rgba(0,0,0,.25);display:none;font-size:13px;line-height:1.6;font-family:inherit}',
    '#xq-import-panel h4{margin:0 0 8px;font-size:15px;color:#ff6a00}',
    '#xq-import-panel .xq-log{white-space:pre-wrap;word-break:break-all;opacity:.9}',
    '#xq-import-panel .xq-ok{color:#1aad19}',
    '#xq-import-panel .xq-err{color:#e64340}'
  ].join(''));

  function ensureDom() {
    if (!btn) {
      btn = document.createElement('button');
      btn.id = 'xq-import-btn';
      btn.textContent = '本地批量导入';
      btn.title = '一次导入多个爬虫脚本文件（.js / .py / .txt）';
      btn.addEventListener('click', openImport);
      document.body.appendChild(btn);
    }
    if (!panel) {
      panel = document.createElement('div');
      panel.id = 'xq-import-panel';
      document.body.appendChild(panel);
    }
  }

  function onSpiderPage() {
    var p = location.pathname.replace(/\/+$/, '');
    return p === SPIDER_PATH || p.indexOf(SPIDER_PATH + '/') === 0;
  }

  function setVisible() {
    ensureDom();
    var show = onSpiderPage();
    btn.style.display = show ? 'block' : 'none';
    if (!show) panel.style.display = 'none';
  }

  function log(msg, cls) {
    var box = panel.querySelector('.xq-log');
    if (!box) {
      panel.innerHTML = '<h4>本地批量导入</h4><div class="xq-log"></div>';
      box = panel.querySelector('.xq-log');
    }
    var line = document.createElement('div');
    if (cls) line.className = cls;
    line.textContent = msg;
    box.appendChild(line);
    panel.scrollTop = panel.scrollHeight;
  }

  function api(method, path, data) {
    var headers = { 'Content-Type': 'application/json' };
    var token = null;
    try { token = window.localStorage.getItem('auth_token'); } catch (e) {}
    if (token) headers['Authorization'] = 'Bearer ' + token;
    return fetch(path, {
      method: method,
      headers: headers,
      body: data === undefined ? undefined : JSON.stringify(data)
    }).then(function (r) {
      return r.json().then(function (j) {
        if (r.status >= 400 || (j && j.success === false)) {
          throw new Error((j && j.message) || ('HTTP ' + r.status));
        }
        return (j && j.data !== undefined) ? j.data : j;
      });
    });
  }

  function importFiles(files) {
    panel.style.display = 'block';
    panel.innerHTML = '';
    log('开始导入 ' + files.length + ' 个文件…');
    var ok = 0, fail = 0, queue = Array.prototype.slice.call(files);

    function next() {
      if (!queue.length) {
        log('完成：成功 ' + ok + ' 个，失败 ' + fail + ' 个', 'xq-ok');
        log('刷新页面后即可在列表中看到新爬虫源。');
        return;
      }
      var f = queue.shift();
      var name = f.name.replace(/\.(js|py|txt)$/i, '');
      var isPy = /\.py$/i.test(f.name);
      var reader = new FileReader();
      reader.onload = function () {
        var code = String(reader.result || '');
        api('POST', '/api/spider-source', {
          name: name,
          type: isPy ? 'python' : 'js',
          language: isPy ? 'python' : 'javascript',
          tags: null,
          remark: '本地批量导入'
        }).then(function (created) {
          if (!created || !created.id) throw new Error('创建源失败：未返回 ID');
          return api('PUT', '/api/spider-source/' + created.id + '/script', { content: code })
            .then(function () { return created; });
        }).then(function (c) {
          ok++;
          log('✓ ' + f.name + ' → ' + (c.type === 'python' ? 'Python' : 'JS') + ' 源', 'xq-ok');
          next();
        }).catch(function (e) {
          fail++;
          log('✗ ' + f.name + ' → ' + (e && e.message ? e.message : e), 'xq-err');
          next();
        });
      };
      reader.onerror = function () {
        fail++;
        log('✗ ' + f.name + ' → 文件读取失败', 'xq-err');
        next();
      };
      reader.readAsText(f, 'utf-8');
    }
    next();
  }

  function openImport() {
    var input = document.createElement('input');
    input.type = 'file';
    input.multiple = true;
    input.accept = '.js,.py,.txt';
    input.style.display = 'none';
    input.addEventListener('change', function () {
      if (input.files && input.files.length) importFiles(input.files);
      document.body.removeChild(input);
    });
    document.body.appendChild(input);
    input.click();
  }

  // 路由切换检测（SPA 不刷新页面）
  function tick() {
    var p = location.pathname;
    if (p !== lastPath) {
      lastPath = p;
      setVisible();
    }
  }
  setInterval(tick, 300);
  window.addEventListener('popstate', tick);
  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', setVisible);
  } else {
    setVisible();
  }
})();
