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
    ttf-freefont \
    libffi-dev \
    openssl-dev

ENV PUPPETEER_SKIP_CHROMIUM_DOWNLOAD=true \
    PUPPETEER_EXECUTABLE_PATH=/usr/bin/chromium-browser \
    PYTHONUNBUFFERED=1 \
    PIP_DISABLE_PIP_VERSION_CHECK=1 \
    PLAYWRIGHT_SKIP_BROWSER_DOWNLOAD=1

WORKDIR /app

# 完善影视类 Python 爬虫常用依赖（可直接运行大多数影视 py 项目）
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
    PyExecJS \
    cloudscraper \
    pyquery \
    parsel \
    tqdm \
    pyaes \
    js2py \
    orjson \
    ujson \
    cchardet \
    certifi \
    idna \
    charset-normalizer || true

# 复制依赖文件并安装 Node 依赖
COPY package*.json ./
RUN npm install --omit=dev && npm cache clean --force

# 额外预装常用 Node 爬虫依赖（包含用户提供的相关包）
RUN npm install --omit=dev \
    crypto-js \
    moment \
    qs \
    cheerio \
    axios \
    node-fetch \
    tough-cookie \
    iconv-lite \
    media-typer \
    cryptography \
    requests \
    list || true

# 复制源码
COPY . .

VOLUME /app/data
EXPOSE 7812

CMD ["sh", "-c", "echo '欢迎使用xiaoqibox' && node src/index.js"]
