/* 全局小交互 */
(function () {
  // 收藏按钮
  document.querySelectorAll('.fav-btn').forEach(function (btn) {
    btn.addEventListener('click', async function () {
      var fd = new FormData();
      fd.append('site', btn.dataset.site || '');
      fd.append('id', btn.dataset.id || '');
      fd.append('name', btn.dataset.name || '');
      fd.append('pic', btn.dataset.pic || '');
      var old = btn.textContent;
      btn.disabled = true;
      try {
        var r = await fetch('/api/favorite', { method: 'POST', body: fd });
        var d = await r.json();
        if (d.ok) {
          btn.textContent = d.fav ? '已收藏' : '收藏';
        } else {
          btn.textContent = old;
          alert(d.msg || '操作失败');
        }
      } catch (e) {
        btn.textContent = old;
        alert('网络异常，请重试');
      } finally {
        btn.disabled = false;
      }
    });
  });

  // 复选输入框自动全选
  document.querySelectorAll('.copy-row input').forEach(function (inp) {
    inp.addEventListener('focus', function () { inp.select(); });
  });
})();

// 通用「复制」按钮：给元素加 data-copy="要复制的文本" 即可
(function () {
  document.querySelectorAll('[data-copy]').forEach(function (btn) {
    btn.addEventListener('click', function () {
      var text = btn.getAttribute('data-copy');
      var done = function () {
        var old = btn.textContent;
        btn.textContent = '已复制';
        setTimeout(function () { btn.textContent = old; }, 1200);
      };
      if (navigator.clipboard && window.isSecureContext) {
        navigator.clipboard.writeText(text).then(done, function () { fallback(text, done); });
      } else {
        fallback(text, done);
      }
    });
  });

  function fallback(text, done) {
    var ta = document.createElement('textarea');
    ta.value = text;
    ta.style.position = 'fixed';
    ta.style.opacity = '0';
    document.body.appendChild(ta);
    ta.select();
    try { document.execCommand('copy'); done(); } catch (e) { alert('复制失败，请手动选中复制'); }
    document.body.removeChild(ta);
  }
})();
