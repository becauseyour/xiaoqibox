# XiaoQiBox = OmniBox Beta 原生内核 + 品牌/功能定制
# 无反向代理：OmniBox 原生监听 7812（SERVER_PORT），对外只有一个端口。
FROM lampon/omnibox:beta

# 端口直接由 OmniBox 原生环境变量控制
ENV SERVER_PORT=7812
ENV TZ=Asia/Shanghai

# 构建阶段：覆盖新 logo、去 omnibox 字样、注入本地批量导入（纯静态改写，零运行时开销）
COPY build/ /xq-build/
RUN python3 /xq-build/patch-static.py /xq-build /app/static && rm -rf /xq-build

# 启动脚本：按 ADMIN_PATH 改写管理端路由后缀，然后拉起原生主程序
COPY entrypoint.sh /usr/local/bin/xq-entrypoint.sh
COPY build/xq-live-init.py /usr/local/bin/xq-live-init.py
RUN chmod +x /usr/local/bin/xq-entrypoint.sh /usr/local/bin/xq-live-init.py

EXPOSE 7812

ENTRYPOINT ["/usr/local/bin/xq-entrypoint.sh"]
