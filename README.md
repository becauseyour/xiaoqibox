# XiaoQiBox（基于 OmniBox Beta 的增强版）

> 不再自己重写后端。本项目 **FROM `lampon/omnibox:beta`**，完整保留 OmniBox 原生能力（JS/Python 爬虫、订阅、网盘、直播、解析、Emby、视频嗅探），只补上 OmniBox 缺的几件事。

## 为什么改成这样

旧的独立实现（`legacy/`）自己写后端，爬虫导入和 Python 执行一直不稳。OmniBox Beta 本身已经把 JS/Python 爬虫执行器做得很好，实测 `type=python` 的爬虫能正常创建并执行。所以更合理的做法是**站在它的肩上做增量**，而不是重复造轮子。

实测结论（OmniBox Beta `v3.2.1-beta.1`）：

| 能力 | OmniBox Beta 原生 | 本增强版 |
|---|---|---|
| JS 爬虫执行 | ✅ | ✅ 保留 |
| Python 爬虫执行 | ✅（需用 `type=python`） | ✅ 保留 + 导入时自动用正确类型 |
| 订阅 / 网盘 / 解析 / Emby / 直播 | ✅ | ✅ 保留 |
| GitHub 批量导入 | ⚠️ 原生有，但匿名调用撞 **403 API 限流** | ✅ 走 `git clone`，不受限流 |
| 本地 `.js/.py` 批量导入 | ❌ | ✅ |
| Python 源正确落盘为 `index.py` | ⚠️ 需知道 `type=python` 这个坑 | ✅ 自动处理 |
| 小七直播多源聚合分组 | ❌ | ✅ |

## 部署

```bash
docker compose up -d --build
```

或：

```bash
docker build -t xiaoqibox:omnibox-beta .
docker run -d --name xiaoqibox --restart unless-stopped \
  -p 7812:7812 \
  -v /data:/app/data \
  -e TZ=Asia/Shanghai \
  -e XQ_LIVE_AUTOREFRESH=1 \
  xiaoqibox:omnibox-beta
```

**对外只需一个端口 7812：**

- **OmniBox 原生主界面**：`http://IP:7812`
- **XiaoQiBox 增强页**：`http://IP:7812/xq`

> 单端口原理：OmniBox 二进制固定监听容器内 **7023**（不读 `PORT`，也不对外），增强服务在 7812 做了一层反向代理——根路径与所有原生 API/静态资源透明转发给 OmniBox，`/xq` 与 `/api/xq/*` 由增强服务自己处理。WebSocket 也一并转发，OmniBox 的实时能力不受影响。因此不用再映射 7023，也不用 `-p 7811:7811`（那是错的）。

## 增强页功能

1. **GitHub 批量导入**：输入仓库地址 → 列出全部 `.js/.py` → 勾选导入或一键全部。用 `git clone` 实现，绕开 OmniBox 原生 GitHub API 的匿名 403 限流；私有仓库可填 Token。
2. **本地批量导入**：多选本地 `.js/.py/.txt` 文件，一次导入；`.py` 自动创建为 `type=python`。
3. **小七直播聚合**：抓取 akiralereal/iptv 等公开源，按央视/卫视/影视/港澳台/体育等分组，写入 OmniBox「直播资源 → IPTV」，支持每天 18:00 自动更新（`XQ_LIVE_AUTOREFRESH=1`）。

所有数据都通过 **OmniBox 自身 API** 写入同一个 `/app/data/data.sqlite`，导入的爬虫和直播在 OmniBox 原生界面里直接可见、可直接运行，不需要二次配置。

## 项目结构

```
.
├── Dockerfile              # FROM lampon/omnibox:beta，安装并启动增强服务
├── entrypoint.sh           # 同时启动 OmniBox 主程序(:7023) 与增强服务(:7812)
├── docker-compose.yml      # 端口与数据卷配置（仅映射 7812）
├── addon/                  # 增强服务
│   ├── server.js           # 增强 API / 静态页 + 兜底反向代理
│   ├── proxy.js            # 单端口反向代理（HTTP + WebSocket -> 7023）
│   ├── github.js           # git clone 方式拉取 GitHub 仓库
│   ├── omni.js             # 通过 OmniBox API 写入数据
│   ├── lives.js            # 小七直播聚合
│   ├── public/index.html   # 增强页
│   └── package.json
└── legacy/                 # 旧的独立实现（已废弃，仅作存档参考）
```

## CI

`.github/workflows/docker.yml` 会在 push 到 `main` 时构建并推送镜像到 GHCR。

## 许可

同原项目，见 [LICENSE](./LICENSE)。OmniBox Beta 镜像版权归其作者所有；本项目仅做增量封装。
