FROM node:20-bookworm-slim

# 安装系统依赖
RUN apt-get update && apt-get install -y --no-install-recommends \
    ca-certificates \
    tzdata \
    curl \
    wget \
    gnupg \
    ffmpeg \
    python3 \
    python3-pip \
    python3-venv \
    && ln -sf /usr/bin/python3 /usr/bin/python \
    && ln -sf /usr/bin/pip3 /usr/bin/pip \
    && rm -rf /var/lib/apt/lists/*

# 安装 Playwright 及浏览器
RUN pip3 install --break-system-packages "playwright>=1.40.0" \
    && python3 -m playwright install chromium --with-deps --only-shell

WORKDIR /app

# 复制应用文件
COPY package*.json ./
RUN npm install --production

COPY . .

# 预安装全局依赖完成
ENV TZ=Asia/Shanghai
EXPOSE 7811

CMD ["node", "server.js"]
