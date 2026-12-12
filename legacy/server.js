const express = require('express');
const app = express();
const port = 7811;

app.use(express.json());

// 欢迎页面
app.get('/', (req, res) => {
  res.send(`
    <!DOCTYPE html>
    <html lang="zh-CN">
    <head>
      <meta charset="UTF-8">
      <title>欢迎使用xiaoqibox</title>
      <style>
        body { font-family: Arial, sans-serif; text-align: center; padding: 50px; background: #f0f8ff; }
        h1 { color: #1e90ff; }
        .info { margin-top: 30px; text-align: left; max-width: 600px; margin-left: auto; margin-right: auto; }
      </style>
    </head>
    <body>
      <h1>欢迎使用xiaoqibox</h1>
      <p>小七电视面板 - 影视聚合平台</p>
      <div class="info">
        <h3>功能说明</h3>
        <ul>
          <li>全局依赖已预装完成，无需手动安装</li>
          <li>网盘配置仅限所有者使用</li>
          <li>订阅链接可选择共享网盘或本地配置</li>
        </ul>
        <p><a href="/api/subscriptions">查看订阅示例</a></p>
      </div>
    </body>
    </html>
  `);
});

// 订阅示例接口：支持 netdiskMode: 'shared' | 'local'
app.get('/api/subscriptions', (req, res) => {
  res.json({
    message: '订阅列表示例',
    subscriptions: [
      {
        id: 'sub1',
        name: '影视订阅示例',
        netdiskMode: 'shared', // 或 'local'
        description: '使用所有者配置的网盘（共享）'
      },
      {
        id: 'sub2',
        name: '本地配置示例',
        netdiskMode: 'local',
        description: '使用订阅者本地网盘配置'
      }
    ],
    note: '参考 OmniBox 等接口，实际生成订阅时可传入 netdiskMode 参数决定是否共享所有者网盘授权。'
  });
});

// 网盘配置接口（仅所有者）
app.get('/api/netdisk/config', (req, res) => {
  res.json({
    message: '网盘配置（仅个人使用）',
    note: '实际授权流程可参考 Alist / PanSou / OmniBox 的 token 绑定方式',
    supported: ['跨克', '阿里云盘', '百度网盘', '115', '天翼云盘']
  });
});

app.listen(port, () => {
  console.log(`XiaoqiBox 运行在端口 ${port} - 欢迎使用xiaoqibox`);
});
