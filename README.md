# XiaoQiBox

欢迎使用 XiaoQiBox！

一站式影视聚合面板，参考 OmniBox 设计，专为影视源管理、网盘个人使用与 OK影视 / TVBox 订阅接口生成优化。

## 特点

- **开箱即用**：Docker 镜像预装全局依赖（Node、Python、Chromium、常用库等），无需自己安装。
- **欢迎界面**：打开面板即显示「欢迎使用xiaoqibox」。
- **管理面板**：源管理、爬虫脚本导入、网盘配置、订阅生成。
- **网盘功能**：网盘仅供自己使用。生成订阅链接时可选择：
  - **共享我的网盘配置**：订阅者使用你配置的网盘（通过面板代理，安全不泄露token）。
  - **使用本地配置**：订阅者使用自己客户端本地配置的网盘。
- **接口生成**：完美支持 TVBox、OK影视、猫影视等订阅接口，一键生成配置链接。
- **兼容 OmniBox 爬虫**：可直接导入 [OmniBox-Spider](https://github.com/Silent1566/OmniBox-Spider) 或你的 [OmniBox-becauseyou](https://github.com/becauseyour/OmniBox-becauseyou) 源。

## 新功能

- **密码保护**：在「设置」页可设置面板密码（可选）。
- **GitHub 一键导入源**：在源管理页粘贴 raw 链接或仓库地址即可导入爬虫。
- **更真实的爬虫执行**：尝试执行存储的 JS 爬虫代码（简单脚本支持）。
- **更完善的网盘代理结构**：共享模式下走代理，不泄露 token。

默认端口仍为 **7812**。

## 快速部署

```bash
git clone https://github.com/becauseyour/xiaoqibox.git
cd xiaoqibox
docker compose up -d --build
```

访问：`http://你的IP:7812`

## 使用说明

1. 打开面板，看到欢迎页。
2. 进入「源管理」添加/导入爬虫脚本（支持 GitHub 一键导入）。
3. 进入「网盘管理」配置你的个人网盘。
4. 进入「订阅管理」新建订阅，选择网盘模式，生成链接复制到 OK影视 / TVBox。
5. 可选在「设置」页设置面板密码。

### 订阅链接示例

- 共享网盘：`http://ip:7812/sub/xxx?netdisk=share`
- 本地网盘：`http://ip:7812/sub/xxx?netdisk=local`

生成的配置兼容标准 TVBox / OK影视 接口格式。

## 免责声明

本项目仅供学习、研究与个人娱乐使用。所有源来自公开信息，请遵守当地法律法规。不提供任何商业服务，版权归原权利人所有。使用者自行承担风险。

欢迎贡献！以后由我维护。
