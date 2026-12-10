FROM node:20-alpine AS base

# 预安装系统依赖
RUN apk add --no-cache \
    python3 \
    py3-pip \
    python3-dev \
    gcc \
    musl-dev \
    libxml2-dev \
    libxslt-dev \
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

# 设置环境变量
ENV PUPPETEER_SKIP_CHROMIUM_DOWNLOAD=true \
    PUPPETEER_EXECUTABLE_PATH=/usr/bin/chromium-browser \
    PYTHONUNBUFFERED=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1

WORKDIR /app

# 内置影视类 Python 爬虫常用依赖
RUN pip3 install --no-cache-dir --break-system-packages \
    requests \
    beautifulsoup4 \
    lxml \
    aiohttp \
    httpx \
    pycryptodome \
    m3u8 \
    urllib3 \
    chardet \
    fake-useragent \
    PyExecJS || true

# 复制依赖文件并安装 Node 依赖
COPY package*.json ./
RUN npm install --omit=dev && npm cache clean --force

# 额外预装常用 Node 爬虫依赖
RUN npm install --omit=dev crypto-js moment qs || true

# 复制源码
COPY . .

# 数据目录
VOLUME /app/data

EXPOSE 7812

CMD ["sh", "-c", "echo '欢迎使用xiaoqibox' && node src/index.js"]
