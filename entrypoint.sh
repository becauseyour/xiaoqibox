#!/bin/sh
# 启动顺序：OmniBox 主程序 (:7023) 保持原样运行，增强服务 (:7812) 旁路与它共存
echo "启动 OmniBox Beta 主程序 (:7023) ..."
cd /app
./main &
OMNI_PID=$!

echo "启动 XiaoQiBox 增强服务 (:7812) ..."
(
  while true; do
    cd /opt/xiaoqibox-addon
    node server.js
    echo "增强服务退出，2 秒后重启..."
    sleep 2
  done
) &

# 容器生命周期跟随 OmniBox 主程序；主程序退出则容器退出
wait "$OMNI_PID"
