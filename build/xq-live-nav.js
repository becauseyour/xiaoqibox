/* XiaoQiBox：移除 OmniBox 原生真人直播入口，直播统一走 /tv 小七直播。
 * 构建阶段已精确删除导航菜单项；此脚本负责：
 *   1) 直接访问 /live* 时跳回 /tv
 *   2) 兜底隐藏任何残留的原生直播链接（兼容 OmniBox 升级导致构建期匹配失败）
 */
(function () {
  'use strict';

  var path = '';
  try { path = window.location.pathname || ''; } catch (e) {}

  if (path === '/live' || path.indexOf('/live/') === 0) {
    try { window.location.replace('/tv'); } catch (e) {}
    return;
  }

  function hideNativeLive() {
    var nodes;
    try {
      nodes = document.querySelectorAll(
        'a[href="/live"], a[href^="/live/"], a[href="/admin/live-platform"]'
      );
    } catch (e) { return; }
    for (var i = 0; i < nodes.length; i++) {
      nodes[i].style.setProperty('display', 'none', 'important');
    }
  }

  if (document.readyState === 'loading') {
    document.addEventListener('DOMContentLoaded', hideNativeLive);
  } else {
    hideNativeLive();
  }
  // SPA 路由切换会重新渲染，定时兜底
  window.setInterval(hideNativeLive, 1500);
})();
