// 品牌改写：把 OmniBox 前端的显示文案改为 XiaoQiBox，并把「长按我的」劫持到控制面板
// 只替换驼峰 OmniBox（显示文案/品牌名），绝不动小写 omnibox（内部标识、API 路径、外链、localStorage key）

// 长按「我的」原有逻辑：桌面端 window.open("/admin")，移动端 location.assign("/admin")
// 改为打开我们自己的控制面板 /xq/control
const LONG_PRESS_OLD = 'c=Cr({onLongPress:()=>{if(o){window.location.assign("/admin");return}window.open("/admin","_blank","noopener,noreferrer")},onClick:()=>s("/me"),delay:500})';
const LONG_PRESS_NEW = 'c=Cr({onLongPress:()=>{if(o){window.location.assign("/xq/control");return}window.open("/xq/control","_blank","noopener,noreferrer")},onClick:()=>s("/me"),delay:500})';

// 顶层导航「我的」的标题提示文案也改一下
const TIP_OLD = '点击进入个人中心；长按新窗口打开管理后台';
const TIP_NEW = '点击进入个人中心；长按打开 XiaoQiBox 控制中心';

function rebrandText(text) {
  if (!text) return text;
  let out = text;
  // 品牌：驼峰形式一律替换（显示文案），小写 omnibox 保持不变（功能标识）
  out = out.replace(/OmniBox/g, 'XiaoQiBox');
  // 长按劫持
  out = out.split(LONG_PRESS_OLD).join(LONG_PRESS_NEW);
  out = out.split(TIP_OLD).join(TIP_NEW);
  return out;
}

// 判断某个响应是否需要改写：首页 HTML 与主 JS
function shouldRewrite(urlPath, contentType) {
  const ct = String(contentType || '');
  if (urlPath === '/' || urlPath === '/index.html') return true;
  if (/\/assets\/index-[^/]+\.js$/.test(urlPath)) return true;
  // 兜底：任何 text/html 都改写标题里的品牌字样
  if (ct.includes('text/html')) return true;
  return false;
}

module.exports = { rebrandText, shouldRewrite };
