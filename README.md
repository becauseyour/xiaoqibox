# XiaoQiBox（基于 OmniBox Beta 的深度定制版）

> 本项目 **FROM `lampon/omnibox:beta`**，完整保留 OmniBox 原生能力（JS/Python 爬虫、订阅、网盘、视频解析、Emby），只做品牌与功能定制。**不使用任何反向代理**，对外只有一个端口 `7812`。

## 特点

- **单端口、无反代**：直接让 OmniBox 原生监听 `7812`（`SERVER_PORT=7812`），不套任何中间代理，零性能损耗。
- **全量品牌定制**：界面里的 `OmniBox` 字样全部替换为 `XiaoQiBox`，logo 换成专属「岐」字图。小写 `omnibox` 是内部标识（API/SDK 路径），保持不变以确保功能正常。
- **管理端后缀可配置**：管理后台入口默认是 `/admin`，部署后可用 `ADMIN_PATH` 环境变量改成任意后缀（如 `/manage`）。
- **本地批量导入内置**：在「爬虫源管理」页新增「本地批量导入」按钮，可一次选择多个 `.js/.py/.txt` 文件导入；`.py` 自动创建为 `type=python`。
- **小七直播（内置、部署即用）**：首次启动自动拉取公开直播源，合并成**一条**名为「小七直播」的 IPTV 源写入，这一个源里用 group-title 分成「央视/卫视/地方/港澳台/体育/影视特色/海外/其他」8 个分组——就像手动添加一条直播源、点进去有很多分组那样。打开「电视」即可播放。已移除 OmniBox 原生真人直播入口（斗鱼/虎牙/B站等），直播统一收敛到「电视」。
- **内置线路测速（自动优选）**：同名频道常有多个播放地址（线路），镜像内置测速：先写全量源保证打开电视立刻有频道，再在后台并发检测每条线路的响应延迟，**每个频道只保留响应最快的两条线路**（数量可配）。测速结果缓存到容器目录，有效期内复用、不重复探测；测速失败自动保留原线路，不影响播放。
- **原生能力全保留**：GitHub 导入、订阅、网盘、解析、Emby 等全部使用 OmniBox 原生实现。

| 能力 | 说明 |
|---|---|
| JS / Python 爬虫执行 | OmniBox 原生（Python 需 `type=python`，导入时自动处理） |
| 订阅 / 网盘 / 解析 / Emby | OmniBox 原生 |
| GitHub 批量导入 | OmniBox 原生 |
| 本地 `.js/.py` 批量导入 | 内置在爬虫源管理页 |
| 电视直播 | **小七直播**（内置，一条源含 8 个分组，部署即用） |
| 真人直播平台（斗鱼/虎牙/B站等） | 已从入口移除 |
| 管理端后缀 | `ADMIN_PATH` 可配置，默认 `admin` |

## 部署

```bash
docker compose up -d --build
```

或：

```bash
docker build -t xiaoqibox:latest .
docker run -d --name xiaoqibox --restart unless-stopped \
  -p 7812:7812 \
  -v /data:/app/data \
  -e TZ=Asia/Shanghai \
  -e SERVER_PORT=7812 \
  -e ADMIN_PATH=admin \
  xiaoqibox:latest
```

访问：

| 入口 | 地址 |
|---|---|
| 主界面（原来的界面） | `http://IP:7812` |
| 管理端（默认后缀） | `http://IP:7812/admin` |
| 管理端（自定义后缀） | 设置 `ADMIN_PATH=manage` 后为 `http://IP:7812/manage` |
| 电视直播 | 主界面顶部「电视」 |

> 说明：OmniBox 原生支持 `SERVER_PORT` 环境变量指定端口（已实测），所以直接监听 `7812`，不需要也不存在反向代理。旧的 `PORT=7811` 写法无效。

## 与 OmniBox 同时部署

**可以，两者互不冲突。** 它们是两个独立容器，用不同的容器名、端口和数据卷即可并存：

```bash
# 1) 原版 OmniBox：容器名 omniboxbeta，端口 7811，独立数据卷
docker run -d --name omniboxbeta --restart unless-stopped \
  -p 7811:7811 \
  -v /data-omnibox:/app/data \
  -e TZ=Asia/Shanghai \
  -e SERVER_PORT=7811 \
  lampon/omnibox:beta

# 2) XiaoQiBox：容器名 xiaoqibox，端口 7812，独立数据卷
docker run -d --name xiaoqibox --restart unless-stopped \
  -p 7812:7812 \
  -v /data-xiaoqibox:/app/data \
  -e TZ=Asia/Shanghai \
  -e SERVER_PORT=7812 \
  -e ADMIN_PATH=admin \
  xiaoqibox:latest
```

三个注意点：

1. **端口必须不同**：每个容器的 `SERVER_PORT` 要与 `-p 宿主:容器` 的容器侧一致（`7811` / `7812`）。
2. **数据卷必须分开**：`/data-omnibox` 与 `/data-xiaoqibox` 不能共用，否则两边会抢同一个数据库文件。
3. **容器名不能重名**：`omniboxbeta` 与 `xiaoqibox` 区分开即可。

> 如果你已经把原版 OmniBox 部署在 `7811`，XiaoQiBox 用 `7812` 直接并行跑即可，不需要停掉原来的。

## 配置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `SERVER_PORT` | `7812` | OmniBox 监听端口（镜像内已设，通常无需改） |
| `ADMIN_PATH` | `admin` | 管理端路径后缀，部署后修改即可生效 |
| `XQ_PUBLIC_BASE` | 容器内回环地址 | 小七直播播放列表基址。默认零配置；仅反向代理/外部访问导致拉取失败时设置，如 `http://192.168.1.100:7812` |
| `XQ_LIVE_INTERVAL_HOURS` | `24` | 小七直播自动更新间隔（小时）。参考 akiralereal/iptv 的每日更新机制，可改成 6 等 |
| `XQ_SPEEDTEST` | `1` | 内置线路测速开关。`1` 开启（真实检测可播、同名频道只留最快线路），`0` 关闭则保留全部线路 |
| `XQ_SPEEDTEST_KEEP` | `2` | 每个频道保留的最快线路数，默认 2 条（可设 1–10） |
| `XQ_SPEEDTEST_WORKERS` | `24` | 测速并发线程数（1–64） |
| `XQ_SPEEDTEST_TIMEOUT` | `4` | 单条线路测速超时秒数（1–15） |
| `XQ_SPEEDTEST_TTL_HOURS` | `24` | 测速结果缓存有效期（小时），期内复用不重复测（1–168） |
| `XQ_SPEEDTEST_KEEP_DEAD` | `0` | `0` 剔除确认不可播的频道（默认，避免点开转圈）；`1` 保留 |
| `XQ_LIVE_DROP_OMNIBOX` | `1` | `1` 自动清理 OmniBox 原生「Omnibox直播」源（默认）；`0` 保留 |
| `XQ_LIVE_EXTRA_SOURCES` | `0` | `1` 追加低可达率的补充源（频道更多但失效线路多，靠测速过滤） |
| `XQ_LIVE_STRICT_CLEAN` | `0` | `1` 只保留小七直播，删除所有其它 IPTV 源 |
| `TZ` | `Asia/Shanghai` | 时区 |

修改管理端后缀后重建/重启容器：

```bash
docker compose down
# 编辑 docker-compose.yml 里的 ADMIN_PATH
docker compose up -d --build
```

## 小七直播说明

直播默认带 **小七直播**——真人直播平台入口（`/live`、管理端「直播平台」）已移除，访问 `/live` 自动跳到「电视」。你也可以在管理端「电视直播」里添加自己的 IPTV 源，日常更新不会删。

机制参考 [akiralereal/iptv](https://github.com/akiralereal/iptv) 的「定时从仓库更新，拉不到用内置版本」：

- **首次拉取 + 缓存**：部署后首次启动立即拉取多个公开源（vbskycn/iptv、akiralereal/iptv 等**公网高可达率**的域名型源），去重后归类为「央视 / 卫视 / 地方 / 港澳台 / 体育 / 影视特色 / 海外 / 其他」8 个分组，合并进**一个** M3U 文件，结果**缓存到容器文件夹 `/data/xq-live/`**（持久化卷，容器重建不丢）。
- **每天自动更新**：默认每 **24 小时**（`XQ_LIVE_INTERVAL_HOURS` 可配）后台重新拉取并**覆盖**缓存、重建 M3U、更新 IPTV；「小七直播」这条源按名称匹配更新，ID 稳定、不重复。
- **失败降级 + 防缩水**：某次拉取全部失败时，自动读取上次缓存继续生成播放列表，直播服务不中断；单个源偶发超时会自动重试一次；若**有源失败**且本次频道数不足上次缓存的 60%（判定为源站异常），保留旧缓存不覆盖。所有源都成功时则正常采用新数据。
- **去 OmniBox 直播**：管理端真人直播入口已移除；IPTV 里的 OmniBox 原生「Omnibox直播」源会在每次同步时**自动清理**（`XQ_LIVE_DROP_OMNIBOX=0` 可关闭），避免电视/OK影视里出现两条源。
- **内置源不能被删除，但可以随时「不用」**：「小七直播」这条源是固定的（每日更新保证它存在）。如果不想用，在管理端「电视直播」里把它**禁用**（关闭启用开关）即可——每日更新会保留禁用状态，不会重新启用，只刷新频道内容。想再用时把开关打开即可。你手动添加的其它源不受影响。
- **可以自己添加直播源**：在管理端「电视直播」里手动添加的任何源都会长期保留，每日自动更新**不会删除**它们。若你希望强制只保留小七直播、清掉所有其它源，设置环境变量 `XQ_LIVE_STRICT_CLEAN=1` 即可（默认关闭）。
- **内置线路测速：真实可播放检测，只留能播的**：不再只看"能不能连上"，而是**真的拉取首包并校验是 m3u8/媒体流**，因此：
  - 自动**剔除内网/电信 IPTV 专网地址**（如 `39.13x.x.x`）——这类地址在公网根本播不了，是"点开转圈"的元凶。
  - **每个频道只保留最快 2 条**线路（`XQ_SPEEDTEST_KEEP` 可改）；**确认不可播的频道会被剔除**（`XQ_SPEEDTEST_KEEP_DEAD=1` 可改为保留）。
  - 流程分两步，互不影响：① 先写全量，打开电视**立刻有频道**；② 后台并发真实检测，测完覆盖为可播线路，结果缓存到 `/data/xq-live/speedtest.json`，`XQ_SPEEDTEST_TTL_HOURS` 内复用。
  - 安全阈值：若某次只有极少频道可播（疑似网络出口受限），会回退保留原列表，避免页面空白；测速本身失败也不影响已写入的全量列表。
  - 想关闭测速、保留全部线路：设 `XQ_SPEEDTEST=0`。
- **播放列表用绝对 URL**：OmniBox 后端会用 IPTV 的 `url` 字段直接发请求，因此默认写入容器内回环地址（`http://127.0.0.1:7812/assets/...`）。反向代理/外部域名访问导致拉取失败时，设置 `XQ_PUBLIC_BASE` 即可。
- **⚠ 外部客户端（OK影视/TVBox 等）订阅后直播放不了，必须设置 `XQ_PUBLIC_BASE`**：OK影视这类 App 是跑在你自己的手机/盒子上，它拿到的播放列表地址若是 `http://127.0.0.1:7812/...`（回环），指的是**App 所在设备自己**，不是服务器，所以拉不到列表。用公网 IP 访问时请加：`-e XQ_PUBLIC_BASE=http://你的公网IP:7812`，重建后订阅即可。
- **CCTV-1 / CCTV-5 / CCTV-6 等主流频道可能缺失**：这类频道的公开直播源绝大多数是**电信 IPTV 内网地址**（如 `39.135.x.x`），只在该省电信宽带内可用，公网任何客户端（含网页、OK影视）都播不了。内置测速会如实剔除它们，只保留真正公网可播的频道。这是公开源生态的客观限制，非本项目缺陷。
- **设了访问密码也能更新**：直播源靠覆盖 `assets/xq-live.m3u` 文件更新（无需 API），即使设了密码定时更新照样生效。
- **⚠ 设了密码 + 挂载旧 data 卷，必须配置 `XQ_LIVE_PASSWORD`**：如果这是你**重新部署**（挂载了之前用过、已设访问密码的 data 卷），且「电视」里看不到「小七直播」，是因为写 IPTV 数据库需要鉴权。请在环境变量里加 `XQ_LIVE_PASSWORD=你的访问密码`，脚本会自动登录写入。全新部署（尚未设密码）不用填。也可改用 `XQ_API_TOKEN` 直接传 Bearer 令牌。

> 公开直播源的可用性与画质由源站决定，个别频道失效属正常现象（内置测速会持续剔除失效线路）。想调整源列表可改 `build/xq-live-init.py` 里的 `SOURCES` 与 `big_group()`，重建镜像生效。

## 本地批量导入用法

进入管理端 →「爬虫源管理」页，右下角出现「本地批量导入」按钮，点击后一次选择多个文件：

- `.js` → 创建为 JS 爬虫（`type=js`）
- `.py` → 创建为 Python 爬虫（`type=python`，落盘为 `index.py`）
- `.txt` → 按 JS 处理（内容为脚本源码）

导入进度与结果在按钮上方的面板里实时显示，完成后刷新页面即可在列表中看到新源。

## 项目结构

```
.
├── Dockerfile              # FROM lampon/omnibox:beta，构建阶段改写静态资源
├── entrypoint.sh           # 按 ADMIN_PATH 改写后缀 + 后台初始化小七直播 + 拉起原生 ./main
├── docker-compose.yml      # 仅映射 7812；SERVER_PORT / ADMIN_PATH / XQ_PUBLIC_BASE
├── build/                  # 构建阶段用的静态改写脚本与资源
│   ├── patch-static.py     # 覆盖 logo + 品牌替换 + 移除原生直播入口 + 注入脚本 + 备份主 JS
│   ├── xq-live-init.py     # 小七直播：拉源/分组/线路测速精简/写 IPTV（运行时）
│   ├── xq-live-nav.js      # /live -> /tv 重定向 + 直播入口兜底隐藏
│   ├── xq-local-import.js  # 爬虫源管理页的本地批量导入按钮
│   ├── logo-218.png        # 新 logo（对齐原生尺寸）
│   └── favicon.png         # 新站点图标源
├── legacy/                 # 旧的独立实现（已废弃，仅作存档参考）
└── .github/workflows/      # CI
```

## CI

`.github/workflows/docker.yml` 会在 push 到 `main` 时构建并推送镜像到 GHCR。

## 许可

同原项目，见 [LICENSE](./LICENSE)。OmniBox Beta 镜像版权归其作者所有；本项目仅做增量封装。
