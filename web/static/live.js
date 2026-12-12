/* 直播页：分组筛选、频道搜索、弹窗播放 */
(function () {
  var grid = document.getElementById('ch-grid');
  if (!grid) return;

  var items = Array.prototype.slice.call(grid.querySelectorAll('.ch-item'));
  var groups = document.querySelectorAll('.group-item');
  var filter = document.getElementById('ch-filter');
  var modal = document.getElementById('live-modal');
  var video = document.getElementById('live-video');
  var title = document.getElementById('live-title');
  var hint = document.getElementById('live-hint');
  var closeBtn = document.getElementById('live-close');
  var toggleSide = document.getElementById('toggle-side');
  var side = document.getElementById('live-side');

  var curGroup = '__all';
  var curKw = '';
  var hls = null;

  function apply() {
    var kw = curKw.trim().toLowerCase();
    var shown = 0;
    items.forEach(function (el) {
      var okGroup = curGroup === '__all' || el.dataset.group === curGroup;
      var okKw = !kw || (el.dataset.name || '').toLowerCase().indexOf(kw) >= 0;
      var show = okGroup && okKw;
      el.style.display = show ? '' : 'none';
      if (show) shown++;
    });
    if (shown === 0) {
      // 无结果时给个提示
      if (!grid.querySelector('.ch-none')) {
        var d = document.createElement('div');
        d.className = 'ch-none muted';
        d.style.padding = '20px';
        d.textContent = '没有匹配的频道';
        grid.appendChild(d);
      }
    } else {
      var n = grid.querySelector('.ch-none');
      if (n) n.remove();
    }
  }

  groups.forEach(function (g) {
    g.addEventListener('click', function () {
      groups.forEach(function (x) { x.classList.remove('on'); });
      g.classList.add('on');
      curGroup = g.dataset.group;
      apply();
      if (window.innerWidth <= 720 && side) side.scrollLeft = 0;
    });
  });

  if (filter) {
    filter.addEventListener('input', function () {
      curKw = filter.value;
      apply();
    });
  }

  function stopPlay() {
    if (hls) { try { hls.destroy(); } catch (e) {} hls = null; }
    if (video) {
      try { video.pause(); } catch (e) {}
      video.removeAttribute('src');
      video.load();
    }
  }

  function openChannel(name, url) {
    if (!modal) return;
    modal.classList.remove('hide');
    if (title) title.textContent = name;
    if (hint) hint.textContent = '正在加载…';
    stopPlay();

    if (window.Hls && window.Hls.isSupported()) {
      hls = new window.Hls({ maxBufferLength: 20, enableWorker: true });
      hls.loadSource(url);
      hls.attachMedia(video);
      hls.on(window.Hls.Events.MANIFEST_PARSED, function () {
        if (hint) hint.textContent = '播放中';
        video.play().catch(function () {});
      });
      hls.on(window.Hls.Events.ERROR, function (_, data) {
        if (!data.fatal) return;
        if (data.type === window.Hls.ErrorTypes.NETWORK_ERROR) {
          hls.startLoad();
        } else if (data.type === window.Hls.ErrorTypes.MEDIA_ERROR) {
          hls.recoverMediaError();
        } else {
          if (hint) hint.textContent = '该频道暂时无法播放，换一个试试';
          hls.destroy();
        }
      });
    } else if (video.canPlayType('application/vnd.apple.mpegurl')) {
      video.src = url;
      video.play().catch(function () {});
      if (hint) hint.textContent = '播放中';
    } else {
      if (hint) hint.textContent = '当前浏览器不支持 HLS，请用 Chrome / Edge / Safari';
    }
  }

  items.forEach(function (el) {
    el.addEventListener('click', function () {
      openChannel(el.dataset.name, el.dataset.url);
    });
  });

  function closeModal() {
    if (!modal) return;
    modal.classList.add('hide');
    stopPlay();
  }
  if (closeBtn) closeBtn.addEventListener('click', closeModal);
  if (modal) {
    modal.addEventListener('click', function (e) {
      if (e.target === modal) closeModal();
    });
  }
  document.addEventListener('keydown', function (e) {
    if (e.key === 'Escape') closeModal();
  });

  if (toggleSide && side) {
    toggleSide.addEventListener('click', function () {
      side.classList.toggle('hide');
    });
  }

  apply();
})();
