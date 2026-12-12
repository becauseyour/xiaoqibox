# XiaoQiBox（基于 OmniBox Beta 的深度定制版）

> 本项目 **FROM `lampon/omnibox:beta`**，完整保留 OmniBox 原生能力（JS/Python 爬虫、订阅、网盘、视频解析、Emby），只做品牌与功能定制。**不使用任何反向代理**，对外只有一个端口 `7812`。

## 特点

- **单端口、无反代**：直接让 OmniBox 原生监听 `7812`（`SERVER_PORT=7812`），不套任何中间代理，零性能损耗。
- **全量品牌定制**：界面里的 `OmniBox` 字样全部替换为 `XiaoQiBox`，logo 换成专属「岐」字图。小写 `omnibox` 是内部标识（API/SDK 路径），保持不变以确保功能正常。
- **管理端后缀可配置**：管理后台入口默认是 `/admin`，部署后可用 `ADMIN_PATH` 环境变量改成任意后缀（如 `/manage`）。
- **本地批量导入内置**：在「爬虫源管理」页新增「本地批量导入」按钮，可一次选择多个 `.js/.py/.txt` 文件导入；`.py` 自动创建为 `type=python`。
- **小七直播（内置、部署即用）**：首次启动自动拉取公开直播源，去重分组为 8 个「小七直播-*」频道组写入 IPTV，打开「电视」即可播放。已移除 OmniBox 原生真人直播入口（斗鱼/虎牙/B站等），直播统一收敛到「电视」。
- **原生能力全保留**：GitHub 导入、订阅、网盘、解析、Emby 等全部使用 OmniBox 原生实现。

| 能力 | 说明 |
|---|---|
| JS / Python 爬虫执行 | OmniBox 原生（Python 需 `type=python`，导入时自动处理） |
| 订阅 / 网盘 / 解析 / Emby | OmniBox 原生 |
| GitHub 批量导入 | OmniBox 原生 |
| 本地 `.js/.py` 批量导入 | 内置在爬虫源管理页 |
| 电视直播 | **小七直播**（内置，8 个分组，部署即用） |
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
| `TZ` | `Asia/Shanghai` | 时区 |

修改管理端后缀后重建/重启容器：

```bash
docker compose down
# 编辑 docker-compose.yml 里的 ADMIN_PATH
docker compose up -d --build
```

## 小七直播说明

- **自动初始化**：首次启动（IPTV 列表为空）时，后台拉取多个公开直播源，按频道名去重、归类为「央视 / 卫视 / 地方 / 港澳台 / 体育 / 影视特色 / 海外 / 其他」8 组写入 IPTV，并把「央视」设为默认组。
- **不覆盖用户数据**：检测到 IPTV 已有数据即跳过初始化；重启不会重复写入，你在管理端做的改动会保留。
- **播放列表用绝对 URL**：OmniBox 后端会用 IPTV 的 `url` 字段直接发请求，因此默认写入容器内回环地址（`http://127.0.0.1:7812/assets/...`）。若你放在反向代理后或改用外部域名访问导致拉取失败，设置 `XQ_PUBLIC_BASE` 为外部可访问基址即可。
- **旧数据兼容**：历史版本写入的相对路径 URL 会在启动时自动迁移为绝对 URL。
- **原生真人直播入口已移除**：斗鱼/虎牙/B站等真人直播平台入口（`/live` 及管理端「直播平台」菜单）已隐藏，访问 `/live` 会自动跳转到「电视」；想看直播请直接用顶部「电视」。

> 公开直播源的可用性与画质由源站决定，个别频道失效属正常现象，可在管理端「电视直播」里自行增删/替换。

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
│   ├── xq-live-init.py     # 小七直播：拉源/分组/写 IPTV/旧 URL 迁移（运行时）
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
