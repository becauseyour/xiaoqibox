#!/bin/sh
# XiaoQiBox = OmniBox Beta（原生监听 7812）+ 静态品牌/功能定制
# 无反向代理：对外只有 7812 一个端口，由 SERVER_PORT 环境变量控制。

set -e

ADMIN_PATH="${ADMIN_PATH:-admin}"
# 清洗后缀：只保留字母数字下划线横线，去掉首尾斜杠
ADMIN_PATH=$(printf '%s' "$ADMIN_PATH" | sed 's#^/*##; s#/*$##' | tr -cd 'A-Za-z0-9_-')
[ -z "$ADMIN_PATH" ] && ADMIN_PATH="admin"

echo "[XiaoQiBox] 管理端后缀: /${ADMIN_PATH}"

APP_DIR="${APP_DIR:-/app}"
STATIC="$APP_DIR/static"
ASSETS="$STATIC/assets"
BASE="$ASSETS/.xq-index-base.js"

# 找到当前主 JS（品牌替换后的产物）
MAIN_JS=""
for f in "$ASSETS"/index-*.js; do
  [ -f "$f" ] && MAIN_JS="$f" && break
done

if [ -n "$MAIN_JS" ] && [ -f "$BASE" ]; then
  cp "$BASE" "$MAIN_JS"
  if [ "$ADMIN_PATH" != "admin" ]; then
    # 仅替换路由/跳转里的 "/admin" 前缀（后端无 /admin 硬编码，安全）
    sed -i "s#\"/admin#\"/${ADMIN_PATH}#g; s#\`/admin#\`/${ADMIN_PATH}#g" "$MAIN_JS"
    echo "[XiaoQiBox] 已改写管理端路由 /admin -> /${ADMIN_PATH}"
  fi
fi

# 让内置脚本知道当前管理后缀（放在 assets/ 下，才能被后端作为静态文件返回）
printf "window.__XQ_ADMIN_PATH__ = '%s';\n" "$ADMIN_PATH" > "$ASSETS/xq-config.js"

echo "[XiaoQiBox] 启动主程序，监听端口 ${SERVER_PORT:-7023} ..."
cd "$APP_DIR"
exec ./main
