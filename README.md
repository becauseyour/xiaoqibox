# XiaoQiBox

欢迎使用 XiaoQiBox！

一站式影视聚合面板，专为影视源管理、网盘个人使用与 OK影视 / TVBox 订阅接口生成优化。

## 完整功能列表

- 开箱即用（预装依赖）+ 欢迎界面
- 源管理 + **GitHub 批量导入**（支持 OmniBox-Spider 仓库）
- **解析规则（parses）** 与 **直播源（lives）** 管理，自动写入订阅
- 网盘仅个人使用 + 订阅可选共享/本地
- **面板内搜索测试**
- **配置一键备份/恢复**
- **更安全的爬虫沙箱执行**
- 密码保护（可选）
- 完美生成 OK影视 / TVBox 兼容订阅接口
- GitHub Actions 自动构建 Docker 镜像到 GHCR

默认端口 **7812**。

## 快速部署

```bash
git clone https://github.com/becauseyour/xiaoqibox.git
cd xiaoqibox
docker compose up -d --build
```

或直接拉取镜像（Actions 构建成功后）：

```bash
docker run -d \
  --name xiaoqibox \
  --restart unless-stopped \
  -p 7812:7812 \
  -v $(pwd)/data:/app/data \
  -e TZ=Asia/Shanghai \
  ghcr.io/becauseyour/xiaoqibox:latest
```

访问：`http://你的IP:7812`

## 使用说明

1. 欢迎页
2. 源管理（手动添加或 GitHub 批量导入）
3. 解析规则与直播源
4. 网盘管理
5. 订阅管理生成接口（自动包含解析与直播）
6. 搜索测试调试爬虫
7. 设置页：密码 + 备份/恢复

生成的链接可直接用于 OK影视 / TVBox。

## 免责声明

本项目仅供学习、研究与个人娱乐使用。所有源来自公开信息，请遵守当地法律法规。不提供任何商业服务，版权归原权利人所有。使用者自行承担风险。

欢迎贡献！以后由我维护。
