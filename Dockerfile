# ---------- 构建阶段 ----------
FROM golang:1.27-alpine AS build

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
FROM alpine:3.22

# tini：作为 PID 1 回收僵尸进程（健康检查 curl、爬虫超时后被杀的孙进程等）
# 若主进程自己当 PID 1 且不处理 SIGCHLD，子进程退出会变成僵尸，堆积后拖垮宿主机调度。
# node/python3：执行 JS/Python 爬虫；精简部署可用 XQ_SPIDER_DOCKER 借容器。
RUN apk add --no-cache ca-certificates tzdata curl tini nodejs python3 && \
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

# 间隔略放宽，降低无意义的 curl 频率；真正查库的 /health 仍保留
HEALTHCHECK --interval=60s --timeout=5s --start-period=30s --retries=3 \
  CMD curl -fsS "http://127.0.0.1:${SERVER_PORT}/health" || exit 1

# tini 作 PID 1，再拉起业务进程；-- 之后是真实入口
ENTRYPOINT ["/sbin/tini", "--", "/app/xiaoqibox"]
