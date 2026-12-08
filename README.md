# XiaoqiBox (小七盒)

欢迎使用 XiaoqiBox！基于 OmniBox 概念的影视聚合面板，适合小七电视（Xiaoqi TV）生态。

## 特点

- 打开即显示「欢迎使用xiaoqibox」
- 全局依赖预装（Node.js, Python, Playwright, FFmpeg 等），无需手动安装
- Docker 一键部署
- 网盘功能保留，但仅个人使用
- 订阅链接支持选择：使用你配置的网盘（共享）或使用订阅者本地配置
- 参考 OmniBox 接口与社区实践完善

## Docker 部署

```bash
docker run -d \
  --name xiaoqibox \
  --restart unless-stopped \
  -p 7811:7811 \
  -v /data:/app/data \
  -e TZ=Asia/Shanghai \
  becauseyour/xiaoqibox:latest
```

或使用 docker-compose.yml：

```yaml
version: '3.8'
services:
  xiaoqibox:
    image: becauseyour/xiaoqibox:latest
    container_name: xiaoqibox
    restart: unless-stopped
    ports:
      - "7811:7811"
    volumes:
      - /data:/app/data
    environment:
      - TZ=Asia/Shanghai
```

访问 `http://你的IP:7811` 即可看到欢迎页面。

## 网盘与订阅功能

- 网盘配置仅限所有者（你自己）使用。
- 生成订阅链接时，可选：
  - **共享网盘**：订阅者使用你已授权的网盘（无需自己配置）
  - **本地配置**：订阅者使用自己的网盘授权
- 接口参考了 OmniBox / MorphoTV 等项目的订阅与网盘处理方式。
- 示例 API：`/api/subscriptions` 返回带有 `netdiskMode` 的示例数据。

## 开发

本仓库包含基础 Dockerfile 与简单面板启动脚本。完整功能可基于此扩展，或集成你的爬虫源（参考 [OmniBox-becauseyou](https://github.com/becauseyour/OmniBox-becauseyou) 仓库）。

欢迎提交 PR 完善功能。

## 免责声明

本项目仅供学习交流使用，请遵守当地法律法规。
