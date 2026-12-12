# XiaoQiBox（基于 OmniBox Beta 的深度定制版）

> 本项目 **FROM `lampon/omnibox:beta`**，完整保留 OmniBox 原生能力（JS/Python 爬虫、订阅、网盘、视频解析、Emby、实时直播），只在静态层面做品牌与功能定制。**不使用任何反向代理**，对外只有一个端口 `7812`。

## 特点

- **单端口、无反代**：直接让 OmniBox 原生监听 `7812`（`SERVER_PORT=7812`），不套任何中间代理，零性能损耗。
- **全量品牌定制**：界面里的 `OmniBox` 字样全部替换为 `XiaoQiBox`，logo 换成专属「岐」字图。小写 `omnibox` 是内部标识（API/SDK 路径），保持不变以确保功能正常。
- **管理端后缀可配置**：管理后台入口默认是 `/admin`，部署后可用 `ADMIN_PATH` 环境变量改成任意后缀（如 `/manage`）。
- **本地批量导入内置**：在「爬虫源管理」页新增「本地批量导入」按钮，可一次选择多个 `.js/.py/.txt` 文件导入；`.py` 自动创建为 `type=python`。
- **原生能力全保留**：GitHub 导入、直播、订阅、网盘、Emby 等全部使用 OmniBox 原生实现。

| 能力 | 说明 |
|---|---|
| JS / Python 爬虫执行 | OmniBox 原生（Python 需 `type=python`，导入时自动处理） |
| 订阅 / 网盘 / 解析 / Emby / 直播 | OmniBox 原生 |
| GitHub 批量导入 | OmniBox 原生 |
| 本地 `.js/.py` 批量导入 | 内置在爬虫源管理页 |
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

> 说明：OmniBox 原生支持 `SERVER_PORT` 环境变量指定端口（已实测），所以直接监听 `7812`，不需要也不存在反向代理。旧的 `PORT=7811` 写法是无效的。

## 配置

| 环境变量 | 默认值 | 说明 |
|---|---|---|
| `SERVER_PORT` | `7812` | OmniBox 监听端口（镜像内已设，通常无需改） |
| `ADMIN_PATH` | `admin` | 管理端路径后缀，部署后修改即可生效 |
| `TZ` | `Asia/Shanghai` | 时区 |

修改管理端后缀后重建/重启容器：

```bash
docker compose down
# 编辑 docker-compose.yml 里的 ADMIN_PATH
docker compose up -d --build
```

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
├── entrypoint.sh           # 按 ADMIN_PATH 改写管理后缀，然后拉起原生 ./main
├── docker-compose.yml      # 仅映射 7812；SERVER_PORT + ADMIN_PATH
├── build/                  # 构建阶段用的静态改写脚本与资源
│   ├── patch-static.py     # 覆盖 logo + 品牌替换 + 注入脚本 + 备份主 JS
│   ├── logo-218.png        # 新 logo（对齐原生尺寸）
│   ├── favicon.png         # 新站点图标源
│   └── xq-local-import.js  # 内置到本地导入按钮
├── legacy/                 # 旧的独立实现（已废弃，仅作存档参考）
└── .github/workflows/      # CI
```

## CI

`.github/workflows/docker.yml` 会在 push 到 `main` 时构建并推送镜像到 GHCR。

## 许可

同原项目，见 [LICENSE](./LICENSE)。OmniBox Beta 镜像版权归其作者所有；本项目仅做增量封装。
