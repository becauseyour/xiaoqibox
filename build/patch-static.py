#!/usr/bin/env python3
"""构建阶段：把 OmniBox 静态资源改造成 XiaoQiBox。

做四件事：
1. 覆盖新 logo（用户提供的「岐」字图）到原生 logo.png / favicon.ico
2. 品牌替换：仅替换驼峰 OmniBox -> XiaoQiBox，保留小写 omnibox（内部标识/API 路径，替换会破坏功能）
3. 去掉 OmniBox 原生真人直播入口（桌面导航/移动导航/管理端「直播平台」菜单），
   仅保留 /tv 承载小七直播 IPTV；并注入 /live -> /tv 重定向兜底
4. 注入本地批量导入脚本、管理后缀配置脚本，保存一份「定制后」的主 JS 备份供启动时改管理后缀

用法: python3 patch-static.py [build_dir] [static_dir]
"""
import os
import shutil
import sys

BUILD = sys.argv[1] if len(sys.argv) > 1 else '/xq-build'
STATIC = sys.argv[2] if len(sys.argv) > 2 else '/app/static'

# 精确删除三处原生真人直播入口（保留「电视直播 /admin/iptv-resource」= 小七直播）
LIVE_NAV_REPLACEMENTS = [
    ('e.jsx(Qt,{to:"/live",children:e.jsx(Y,{variant:"ghost",size:"sm",className:"text-sm font-medium hover:bg-muted/80",children:"直播"})}),',
     '桌面顶部导航「直播」'),
    ('e.jsxs(Qt,{to:"/live",className:`flex flex-col items-center gap-0.5 px-1.5 py-1.5 rounded-lg transition-colors ${d("/live")?"text-primary ":"hover:bg-muted/80"}`,children:[e.jsx(on,{className:"w-5 h-5"}),e.jsx("span",{className:"text-[11px] font-medium leading-none",children:"直播"})]}),',
     '移动端底部导航「直播」'),
    ('{title:"直播平台",url:"/admin/live-platform",icon:on,isActive:i==="live-platform"},',
     '管理端「直播平台」菜单'),
]


def log(msg):
    print('[xq-patch]', msg, flush=True)


def rebrand_file(path):
    """只替换驼峰 OmniBox；小写 omnibox 是内部标识，不动。"""
    try:
        with open(path, encoding='utf-8', errors='replace') as f:
            s = f.read()
    except Exception as e:
        log(f'跳过 {path}: {e}')
        return
    n = s.count('OmniBox')
    if n:
        with open(path, 'w', encoding='utf-8') as f:
            f.write(s.replace('OmniBox', 'XiaoQiBox'))
        log(f'品牌替换 {n} 处: {os.path.basename(path)}')


def strip_live_nav(path):
    """精确删除主 JS 中的原生真人直播入口；匹配不到则告警，靠注入脚本兜底。"""
    try:
        with open(path, encoding='utf-8', errors='replace') as f:
            s = f.read()
    except Exception as e:
        log(f'读取主 JS 失败，跳过直播入口移除: {e}')
        return
    changed = False
    for old, desc in LIVE_NAV_REPLACEMENTS:
        n = s.count(old)
        if n:
            s = s.replace(old, '')
            changed = True
            log(f'已移除: {desc}（{n} 处）')
        else:
            log(f'警告: 未匹配到 {desc}，将由注入脚本兜底隐藏')
    if changed:
        with open(path, 'w', encoding='utf-8') as f:
            f.write(s)


def main():
    # 1) 新 logo
    logo_src = os.path.join(BUILD, 'logo-218.png')
    if os.path.exists(logo_src):
        shutil.copy(logo_src, os.path.join(STATIC, 'images', 'logo.png'))
        log('已覆盖 images/logo.png')
    fav_src = os.path.join(BUILD, 'favicon.png')
    if os.path.exists(fav_src):
        try:
            from PIL import Image
            im = Image.open(fav_src).convert('RGBA')
            im.save(os.path.join(STATIC, 'favicon.ico'), format='ICO',
                    sizes=[(16, 16), (32, 32), (48, 48)])
            log('已覆盖 favicon.ico')
        except Exception as e:
            log(f'favicon 生成失败（保留原图）: {e}')

    # 2) 品牌替换：仅处理前端展示层，绝不碰 sdk/js/catvod/templates 下的爬虫脚本
    #    （那些文件里的 OmniBox 是 SDK 类名/对象名，替换会破坏 Python/JS 爬虫执行）
    rebrand_file(os.path.join(STATIC, 'index.html'))
    rebrand_file(os.path.join(STATIC, 'manifest.json'))
    assets = os.path.join(STATIC, 'assets')
    if os.path.isdir(assets):
        for fn in sorted(os.listdir(assets)):
            if fn.endswith(('.js', '.css')):
                rebrand_file(os.path.join(assets, fn))

    # 3) 找到主 JS，移除原生真人直播入口
    main_js = None
    if os.path.isdir(assets):
        for fn in sorted(os.listdir(assets)):
            if fn.startswith('index-') and fn.endswith('.js'):
                main_js = os.path.join(assets, fn)
                break
    if main_js:
        strip_live_nav(main_js)
    else:
        log('警告: 未找到主 JS，直播入口移除与后缀改写将不可用')

    # 4) 注入脚本：管理后缀配置 + 本地批量导入 + 直播入口兜底
    #    OmniBox 只把 /assets/* /images/* /favicon.ico 作为静态文件，
    #    其他路径走 SPA fallback（返回 index.html），所以脚本必须放 assets/ 下。
    assets_dir = os.path.join(STATIC, 'assets')
    os.makedirs(assets_dir, exist_ok=True)
    for name in ('xq-local-import.js', 'xq-live-nav.js'):
        src = os.path.join(BUILD, name)
        if os.path.exists(src):
            shutil.copy(src, os.path.join(assets_dir, name))

    index_path = os.path.join(STATIC, 'index.html')
    with open(index_path, encoding='utf-8', errors='replace') as f:
        html = f.read()
    if 'xq-local-import.js' not in html:
        tags = ('  <script src="/assets/xq-config.js"></script>\n'
                '  <script src="/assets/xq-live-nav.js"></script>\n'
                '  <script src="/assets/xq-local-import.js"></script>\n')
        html = html.replace('</body>', tags + '  </body>')
        with open(index_path, 'w', encoding='utf-8') as f:
            f.write(html)
        log('已注入 管理后缀配置 + 直播入口兜底 + 本地批量导入 脚本到 index.html')

    # 默认管理后缀配置（启动时 entrypoint 会按 ADMIN_PATH 覆盖）
    with open(os.path.join(assets_dir, 'xq-config.js'), 'w', encoding='utf-8') as f:
        f.write("window.__XQ_ADMIN_PATH__ = 'admin';\n")
    log('已生成默认 assets/xq-config.js (admin)')

    # 5) 保存定制后的主 JS 备份，供启动时按 ADMIN_PATH 改路由后缀（幂等基准）
    if main_js:
        shutil.copy(main_js, os.path.join(assets_dir, '.xq-index-base.js'))
        log(f'已保存主 JS 备份: {os.path.basename(main_js)} -> .xq-index-base.js')

    log('完成')


if __name__ == '__main__':
    main()
