# ---------- 构建阶段 ----------
FROM golang:1.21-alpine AS build

ARG VERSION=dev
ENV CGO_ENABLED=0 GOOS=linux

RUN apk add --no-cache git ca-certificates tzdata

WORKDIR /src

# 先拷贝依赖清单，利用缓存
COPY go.mod go.sum ./
RUN go mod download

COPY . .

RUN go build -trimpath \
      -ldflags="-s -w -X main.version=${VERSION}" \
      -o /out/xiaoqibox .

# ---------- 运行阶段 ----------
FROM alpine:3.20

# node 用于执行 JS 爬虫脚本（Python 爬虫用系统的 python3，没有时可用 XQ_SPIDER_DOCKER 借容器）
RUN apk add --no-cache ca-certificates tzdata curl nodejs python3 && \
    addgroup -S app && adduser -S -G app app

ENV TZ=Asia/Shanghai \
    SERVER_PORT=7812 \
    XQ_DATA_DIR=/app/data

WORKDIR /app
COPY --from=build /out/xiaoqibox /app/xiaoqibox
RUN mkdir -p /app/data && chown -R app:app /app

USER app
VOLUME ["/app/data"]
EXPOSE 7812

HEALTHCHECK --interval=30s --timeout=5s --start-period=20s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${SERVER_PORT}/health" || exit 1

ENTRYPOINT ["/app/xiaoqibox"]
