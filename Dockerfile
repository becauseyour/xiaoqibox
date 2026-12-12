# XiaoQiBox 增强版 = OmniBox Beta + XiaoQiBox 增量服务
# 基于官方完整版镜像（含 Node + Python + Playwright + Chromium + ffmpeg，原生支持 Python 爬虫）
FROM lampon/omnibox:beta

# 增强服务依赖（git 已在基础镜像中；axios/express 用镜像自带 node 环境安装到独立目录，不污染 OmniBox）
COPY addon/package*.json /opt/xiaoqibox-addon/
WORKDIR /opt/xiaoqibox-addon
RUN npm install --omit=dev --registry=https://registry.npmjs.org && npm cache clean --force

COPY addon/ /opt/xiaoqibox-addon/
COPY entrypoint.sh /usr/local/bin/xq-entrypoint.sh
RUN chmod +x /usr/local/bin/xq-entrypoint.sh

# 单端口：7812 对外提供 OmniBox 主界面(/) 与增强页(/xq)；7023 仅容器内供代理转发
EXPOSE 7812

ENTRYPOINT ["/usr/local/bin/xq-entrypoint.sh"]
