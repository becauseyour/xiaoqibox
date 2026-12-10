# XiaoQiBox

欢迎使用 XiaoQiBox！

一站式影视聚合面板，参考 OmniBox 设计。

- **根路径** `http://ip:7812` ：OmniBox 风格播放界面（搜索、卡片、播放）
- **管理端** `http://ip:7812/admin` ：管理面板（后缀可自定义，默认 admin）

## 特点

- 开箱即用：Docker 预装 Node / Python / 常用依赖
- 欢迎使用xiaoqibox
- 播放页 + 管理页分离
- 爬虫支持 JS / Python
- GitHub 仓库浏览 + 选择性导入 + 一键递归导入全部 JS/PY
- 解析规则、直播源管理
- 网盘仅个人使用，订阅可选共享/本地
- 订阅格式：TVBox / OK影视 / 影视仓 / 猫源
- 面板内搜索测试、备份恢复、密码保护
- 管理端移动端适配

## 快速部署

```bash
docker compose up -d --build
```

或：

```bash
docker run -d --name xiaoqibox --restart unless-stopped \
  -p 7812:7812 -v $(pwd)/data:/app/data -e TZ=Asia/Shanghai \
  ghcr.io/becauseyour/xiaoqibox:latest
```

默认端口 **7812**。

## 使用

1. 打开 `http://ip:7812` 进入播放页。
2. 点击右上角「管理」或直接访问 `/admin` 进入管理端。
3. 在「爬虫管理」中导入 OmniBox-Spider 或自己的源。
4. 可在设置中修改管理端后缀。

## 免责声明

仅供学习研究与个人娱乐。请遵守法律法规。
