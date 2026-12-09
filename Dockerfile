FROM node:20-alpine AS base

# 预安装全局依赖，无需用户自己安装
RUN apk add --no-cache \
    python3 \
    py3-pip \
    git \
    curl \
    wget \
    bash \
    chromium \
    nss \
    freetype \
    harfbuzz \
    ca-certificates \
    ttf-freefont

# 设置环境变量供puppeteer/playwright使用（如需视频嗅探）
ENV PUPPETEER_SKIP_CHROMIUM_DOWNLOAD=true \
    PUPPETEER_EXECUTABLE_PATH=/usr/bin/chromium-browser \
    PYTHONUNBUFFERED=1

WORKDIR /app

# 复制依赖文件并安装（使用 npm install 避免必须有完整 lockfile）
COPY package*.json ./
RUN npm install --omit=dev && npm cache clean --force

# 复制源码
COPY . .

# 数据目录
VOLUME /app/data

# 暴露端口（默认7812，避免与OmniBox冲突）
EXPOSE 7812

# 启动时输出欢迎信息
CMD ["sh", "-c", "echo '欢迎使用xiaoqibox' && node src/index.js"]
