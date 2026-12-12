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
DATA_DIR="${DATA_DIR:-/app/data}"
STATIC="$APP_DIR/static"
ASSETS="$STATIC/assets"
BASE="$ASSETS/.xq-index-base.js"
LIVE_CACHE="$DATA_DIR/xq-live"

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

PORT="${SERVER_PORT:-7023}"
echo "[XiaoQiBox] 启动主程序，监听端口 ${PORT} ..."
cd "$APP_DIR"

# 后台启动 OmniBox 主程序，容器生命周期跟随它
./main &
MAIN_PID=$!

# 小七直播：首启拉取 + 定时覆盖更新（拉不到用缓存）
LIVE_INIT="${XQ_LIVE_INIT:-/usr/local/bin/xq-live-init.py}"
LIVE_PID=""
if [ -f "$LIVE_INIT" ]; then
  INTERVAL_H="${XQ_LIVE_INTERVAL_HOURS:-24}"
  # 只保留正整数，非法值回退 24
  case "$INTERVAL_H" in ''|*[!0-9]*) INTERVAL_H=24;; esac
  [ "$INTERVAL_H" -lt 1 ] && INTERVAL_H=24
  INTERVAL_S=$((INTERVAL_H * 3600))
  echo "[XiaoQiBox] 小七直播自动更新间隔: ${INTERVAL_H} 小时"

  (
    # 等待主程序就绪
    ready=0
    for i in $(seq 1 30); do
      if curl -fsS "http://127.0.0.1:${PORT}/health" >/dev/null 2>&1; then ready=1; break; fi
      sleep 1
    done
    if [ "$ready" != "1" ]; then
      echo "[XiaoQiBox] 等待主程序超时，小七直播初始化跳过"
      exit 0
    fi
    # 首次同步
    echo "[XiaoQiBox] 首次初始化小七直播..."
    python3 "$LIVE_INIT" "http://127.0.0.1:${PORT}" "$ASSETS" "$LIVE_CACHE" || \
      echo "[XiaoQiBox] 首次直播初始化跳过/失败（不影响主程序）"
    # 定时覆盖更新
    while true; do
      sleep "$INTERVAL_S"
      echo "[XiaoQiBox] 定时更新小七直播..."
      python3 "$LIVE_INIT" "http://127.0.0.1:${PORT}" "$ASSETS" "$LIVE_CACHE" || \
        echo "[XiaoQiBox] 本次定时更新失败，沿用缓存"
    done
  ) &
  LIVE_PID=$!
fi

# 主程序退出则容器退出；转发终止信号（含定时更新子进程）
trap 'kill "$MAIN_PID" "$LIVE_PID" 2>/dev/null || true' TERM INT
wait "$MAIN_PID"
