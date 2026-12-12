// GitHub 工具：用 git clone 绕过 GitHub REST API 匿名限流（OmniBox 原生 github/import 会撞 403）
const path = require('path');
const fs = require('fs');
const os = require('os');
const { execFile } = require('child_process');
const { promisify } = require('util');
const execFileAsync = promisify(execFile);

function parseRepoUrl(raw) {
  if (!raw) return null;
  let u = String(raw).trim().replace(/\.git$/i, '').split('?')[0].split('#')[0].replace(/\/+$/, '');
  const m = u.match(/github\.com\/([^\/]+)\/([^\/]+)/i);
  return m ? { owner: m[1], repo: m[2] } : null;
}

// 用 git clone 拉取仓库，返回 [{path, name, code}]，避免 GitHub API 限流
async function cloneRepo(owner, repo, token) {
  const tmp = fs.mkdtempSync(path.join(os.tmpdir(), 'xq-gh-'));
  const auth = token ? token.replace(/^https?:\/\//, '') : '';
  const urls = [];
  if (auth) urls.push(`https://${auth}@github.com/${owner}/${repo}.git`);
  urls.push(
    `https://ghproxy.net/https://github.com/${owner}/${repo}.git`,
    `https://github.com/${owner}/${repo}.git`
  );
  let lastErr = '';
  for (const url of urls) {
    try {
      await execFileAsync('git', ['clone', '--depth', '1', '--single-branch', url, tmp], {
        timeout: 240000,
        env: { ...process.env, GIT_TERMINAL_PROMPT: '0' }
      });
      return { tmp, files: walkJsPy(tmp) };
    } catch (e) {
      lastErr = e.message || String(e);
      // 清理后重试
      for (const f of fs.readdirSync(tmp)) fs.rmSync(path.join(tmp, f), { recursive: true, force: true });
    }
  }
  try { fs.rmSync(tmp, { recursive: true, force: true }); } catch (_) {}
  throw new Error('git clone 失败: ' + lastErr);
}

function walkJsPy(root) {
  const out = [];
  // 只跳过依赖与版本库目录；tests/docs 保留，由展示层决定是否列出
  const skip = /(^|\/)(node_modules|\.git)(\/|$)/i;
  function walk(dir, rel) {
    let entries;
    try { entries = fs.readdirSync(dir, { withFileTypes: true }); } catch (_) { return; }
    for (const e of entries) {
      if (e.name === '.git') continue;
      const full = path.join(dir, e.name);
      const r = rel ? rel + '/' + e.name : e.name;
      if (e.isDirectory()) {
        if (!skip.test(r + '/')) walk(full, r);
      } else if (/\.(js|py)$/i.test(e.name) && !skip.test(r)) {
        try { out.push({ path: r, name: e.name, code: fs.readFileSync(full, 'utf-8') }); } catch (_) {}
      }
    }
  }
  walk(root, '');
  return out;
}

// 列表展示时过滤掉测试/文档类文件
function isDisplayable(p) {
  return !/(^|\/)(tests?|docs|\.github|dist|build)(\/|$)/i.test(p);
}

function cleanup(tmp) { try { fs.rmSync(tmp, { recursive: true, force: true }); } catch (_) {} }

module.exports = { parseRepoUrl, cloneRepo, cleanup, isDisplayable };
