#!/usr/bin/env python3
"""构建阶段：把 OmniBox 静态资源改造成 XiaoQiBox。

做三件事：
1. 覆盖新 logo（用户提供的「岐」字图）到原生 logo.png / favicon.ico
2. 品牌替换：仅替换驼峰 OmniBox -> XiaoQiBox，保留小写 omnibox（内部标识/API 路径，替换会破坏功能）
3. 注入本地批量导入脚本，并保存一份「仅品牌替换」的原始 JS 备份供启动时改管理后缀

用法: python3 patch-static.py [build_dir] [static_dir]
"""
import os
import shutil
import sys

BUILD = sys.argv[1] if len(sys.argv) > 1 else '/xq-build'
STATIC = sys.argv[2] if len(sys.argv) > 2 else '/app/static'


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

    # 3) 注入本地批量导入脚本 + 管理后缀配置脚本
    #    注意：OmniBox 只把 /assets/* /images/* /favicon.ico 作为静态文件，
    #    其他路径走 SPA fallback（返回 index.html），所以脚本必须放 assets/ 下。
    assets_dir = os.path.join(STATIC, 'assets')
    os.makedirs(assets_dir, exist_ok=True)
    inject_src = os.path.join(BUILD, 'xq-local-import.js')
    if os.path.exists(inject_src):
        shutil.copy(inject_src, os.path.join(assets_dir, 'xq-local-import.js'))
        index_path = os.path.join(STATIC, 'index.html')
        with open(index_path, encoding='utf-8', errors='replace') as f:
            html = f.read()
        if 'xq-local-import.js' not in html:
            tags = ('  <script src="/assets/xq-config.js"></script>\n'
                    '  <script src="/assets/xq-local-import.js"></script>\n')
            html = html.replace('</body>', tags + '  </body>')
            with open(index_path, 'w', encoding='utf-8') as f:
                f.write(html)
            log('已注入管理后缀配置 + 本地批量导入脚本到 index.html')

    # 默认管理后缀配置（启动时 entrypoint 会按 ADMIN_PATH 覆盖）
    with open(os.path.join(assets_dir, 'xq-config.js'), 'w', encoding='utf-8') as f:
        f.write("window.__XQ_ADMIN_PATH__ = 'admin';\n")
    log('已生成默认 assets/xq-config.js (admin)')

    # 4) 保存品牌替换后的主 JS 备份，供启动时按 ADMIN_PATH 改路由后缀
    assets = os.path.join(STATIC, 'assets')
    main_js = None
    for fn in sorted(os.listdir(assets)):
        if fn.startswith('index-') and fn.endswith('.js'):
            main_js = os.path.join(assets, fn)
            break
    if main_js:
        shutil.copy(main_js, os.path.join(assets, '.xq-index-base.js'))
        log(f'已保存主 JS 备份: {os.path.basename(main_js)} -> .xq-index-base.js')
    else:
        log('警告: 未找到主 JS，管理后缀改写将不可用')

    log('完成')


if __name__ == '__main__':
    main()
