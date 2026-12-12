/* 播放页：解析地址 -> 播放 -> 记录进度 */
(function () {
  var cfg = window.__PLAY__;
  if (!cfg) return;

  var video = document.getElementById('video');
  var mask = document.getElementById('player-mask');
  var msg = document.getElementById('player-msg');
  var hls = null;
  var lastSave = 0;
  var started = false;

  function fail(text) {
    if (!mask) return;
    mask.classList.remove('hide');
    var sp = mask.querySelector('.spinner');
    if (sp) sp.classList.add('hide');
    if (msg) msg.textContent = text;
  }

  // 解析服务有时要求带 Referer / UA，这里把后端给的 header 传给播放器
  function parseHeaders(list) {
    var out = {};
    (list || []).forEach(function (item) {
      var i = String(item).indexOf('=');
      if (i > 0) out[String(item).slice(0, i)] = String(item).slice(i + 1);
    });
    return out;
  }

  function play(url, headers) {
    if (!url) { fail('没有拿到播放地址'); return; }
    if (mask) mask.classList.add('hide');

    if (window.Hls && window.Hls.isSupported() && /\.m3u8(\?|$)/i.test(url)) {
      var opt = { maxBufferLength: 30, enableWorker: true };
      if (headers && Object.keys(headers).length) {
        opt.xhrSetup = function (xhr) {
          for (var k in headers) {
            try { xhr.setRequestHeader(k, headers[k]); } catch (e) {}
          }
        };
      }
      hls = new window.Hls(opt);
      hls.loadSource(url);
      hls.attachMedia(video);
      hls.on(window.Hls.Events.ERROR, function (_, data) {
        if (!data.fatal) return;
        if (data.type === window.Hls.ErrorTypes.NETWORK_ERROR) {
          hls.startLoad();
        } else if (data.type === window.Hls.ErrorTypes.MEDIA_ERROR) {
          hls.recoverMediaError();
        } else {
          fail('视频源加载失败，可能已失效，换条线路试试');
        }
      });
    } else if (video.canPlayType('application/vnd.apple.mpegurl') || !/\.m3u8/i.test(url)) {
      video.src = url;
    } else {
      fail('当前浏览器不支持 HLS 播放，请换用 Chrome / Edge / Safari');
      return;
    }

    if (cfg.resume && cfg.resume > 3) {
      video.addEventListener('loadedmetadata', function once() {
        video.removeEventListener('loadedmetadata', once);
        try { video.currentTime = cfg.resume; } catch (e) {}
      });
    }
    video.play().catch(function () {});
  }

  async function load() {
    try {
      var q = '/api/resolve?site=' + encodeURIComponent(cfg.site) +
              '&id=' + encodeURIComponent(cfg.id) +
              '&line=' + cfg.line + '&ep=' + cfg.ep;
      var r = await fetch(q, { credentials: 'same-origin' });
      var d = await r.json();
      if (!d.ok) throw new Error(d.msg || '解析失败');
      play(d.url, parseHeaders(d.headers));
    } catch (e) {
      fail('播放失败：' + e.message);
    }
  }

  function save(force) {
    if (!video || !video.currentTime) return;
    var now = Date.now();
    if (!force && now - lastSave < 15000) return;
    lastSave = now;
    var body = {
      site: cfg.site, id: cfg.id, name: cfg.name, pic: cfg.pic,
      ep_name: cfg.epName, ep_index: cfg.ep, position: video.currentTime
    };
    fetch('/api/history', {
      method: 'POST',
      headers: { 'Content-Type': 'application/json' },
      credentials: 'same-origin',
      body: JSON.stringify(body)
    }).catch(function () {});
  }

  if (video) {
    video.addEventListener('play', function () { started = true; });
    video.addEventListener('timeupdate', function () { save(false); });
    video.addEventListener('pause', function () { if (started) save(true); });
    video.addEventListener('ended', function () {
      save(true);
      var next = document.getElementById('next-ep');
      if (next) next.click();
    });
    window.addEventListener('beforeunload', function () { if (started) save(true); });
  }

  // 上一集 / 下一集
  var prev = document.getElementById('prev-ep');
  var next = document.getElementById('next-ep');
  if (prev) {
    prev.disabled = cfg.ep <= 0;
    prev.addEventListener('click', function () {
      if (cfg.ep > 0) location.href = epURL(cfg.ep - 1);
    });
  }
  if (next) {
    next.disabled = cfg.ep >= cfg.epCount - 1;
    next.addEventListener('click', function () {
      if (cfg.ep < cfg.epCount - 1) location.href = epURL(cfg.ep + 1);
    });
  }
  function epURL(ep) {
    return '/play?site=' + encodeURIComponent(cfg.site) +
           '&id=' + encodeURIComponent(cfg.id) +
           '&line=' + cfg.line + '&ep=' + ep;
  }

  load();
})();
