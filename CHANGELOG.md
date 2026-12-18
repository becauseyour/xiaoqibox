# 更新日志

本项目遵循 [语义化版本](https://semver.org/lang/zh-CN/)。镜像标签中
`latest` 跟随 `main` 分支，`x.y.z` 对应 Git tag `vx.y.z`。

## 未发布
### 新增
- **影视源健康度**：每次聚合顺手记下各站成功/失败次数、最后错误与最后
  成功时间（仅内存，重启清零）。管理后台总览按成功率升序展示，最差的
  排最前；首页与搜索页在部分源无响应时提示「N 个资源站中有 M 个暂时
  无响应，结果可能不全」。用户报「搜不到东西」时能一眼看出是哪个源挂了。

### 修复
- **模板渲染中断返回半截页面**：原先直接往 ResponseWriter 写，模板执行
  到一半出错时已写出的 HTML 收不回来，浏览器看到「导航栏正常、内容戛然而止」
  却仍是 200。改为先渲染到内存缓冲，出错时换成完整错误页并返回 500。
- **站点健康度漏记成功**：`siteItem` 的成功分支没带站点名，`reporter`
  收到空名直接跳过，导致只记录失败、成功率恒为 0%，所有正常站都被
  误标为异常。补上成功分支的站点名，并加两条走完整 search 链路的用例。
- **僵尸进程拖垮宿主机**：镜像入口改为 `tini` 作 PID 1，compose 增加 `init: true`。
  健康检查 `curl`、爬虫超时后被杀的孙进程会挂到 PID 1；主进程若不回收
  `SIGCHLD` 会累积上千僵尸，2 核机器 load 可飙到十几并引发高 iowait。
  健康检查间隔由 30s 调整为 60s。

### 安全
- Cookie 增加 `Secure` 标志，按 `r.TLS` 与 `X-Forwarded-Proto` 动态判断，
  纯 HTTP 部署不会因升级而登录失效。
- 新增 CSP（`base-uri` / `form-action` / `object-src` / `frame-ancestors`）、
  `Permissions-Policy`；HSTS 仅在确认 HTTPS 时下发。
- 非幂等请求增加 Origin / Referer 同源校验，配合 `Sec-Fetch-Site`，
  挡掉跨站伪造提交。反代下只比较主机名。
- 新增按 IP 的令牌桶限流，保护会打上游的接口（默认 60 次/分）。
- 修复 IP 伪造绕过：`clientIP` 原先无条件采信 `X-Forwarded-For`，任何人
  每次请求换一个假 IP 即可同时绕过限流与登录失败锁定。现在只有
  `XQ_TRUST_PROXY=1`（确认前面挂了自己的反代）时才读转发头。
- `/metrics` 默认只对内网与本机开放，公网来源返回 404。
  `XQ_METRICS_TOKEN` 可下发 Bearer token，`XQ_METRICS_PUBLIC=1` 完全公开。

### 新增
- `/metrics` 端点，Prometheus 文本格式：请求计数、延迟直方图、缓存命中率、
  直播频道数、运行时读数。
- 结构化访问日志：方法、路径、状态码、字节数、耗时、IP、用户 ID、请求 ID、
  拒绝原因。只记路径不记 query。
- `internal/logx`：分级日志，`XQ_LOG_LEVEL` 控制。
- 每日数据维护：清理过期登录日志 / 观看记录 / 邀请码，`VACUUM` 回收空间，
  `VACUUM INTO` 在线备份并保留最近 7 份。
- 启动时校验配置，非法值修正为默认并告警，不再静默沿用。
- 数据库迁移版本化：`schema_migrations` 表 + 按版本号顺序执行的迁移步骤。
  已完成的跳过，中途失败停在该版本并提示，重启从断点继续。管理后台总览
  显示当前版本。
- `/health` 改为真实探测：`PingContext` + `SELECT 1`，2 秒超时，数据库
  不可用返回 503 `{"status":"degraded"}`。
- compose 补 `healthcheck` 与日志轮转（`10m × 3`）。

### 变更
- Go 版本要求提升到 1.26，CI 与镜像使用 1.27。
- CI 从「vet + build」升级为完整门禁：gofmt、vet、staticcheck、单元测试、
  竞态检测、覆盖率门槛（`internal/web` ≥ 20%）。镜像构建必须测试通过。
- 镜像增加 semver 标签，打 `v*` tag 会自动产出对应版本镜像。

### 性能（承接上一轮）
- `/live` 从 51 QPS 提升到约 2380 QPS：content 片段按「数据版本 + 站点名 +
  30 秒时间片」缓存，命中时跳过 `Groups()`/`Stats()` 的深拷贝。
- `/detail` 从 690 QPS 提升到约 7138 QPS：60 秒 TTL + 同 key 单飞，
  避免热点影片把并发 1:1 放大到上游。
- 订阅 M3U 协商 gzip，1.34 MB → 178 KB。
- 登录不再同步等待归属地查询，公网 IP 登录从 2.09s 降到 0.09s。

### 修复（其它）
- `resultCache.load` 的 `fn` panic 时，同 key 等待者不再永久阻塞。
- 详情页缓存并发写导致的竞态。
- 登录跳转只接受站内路径，挡掉反斜杠归一化与头注入。
- MP4 线路被误判为不可用：`looksPlayable` 用 `len(raw) > 12` 判断
  `ftyp` box，而标准 12 字节的 `ftypisom` 头刚好等于 12，边界条件
  写反导致漏判。改为 `>= 8`（读 `raw[4:8]` 只需 8 字节）。

## 0.1.0

首个可用版本：多站聚合搜索、TVBox / M3U 订阅、直播源聚合与 EPG、
爬虫脚本运行、用户与邀请码管理、管理后台。
