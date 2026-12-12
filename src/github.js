const path = require('path');
const fs = require('fs');
const axios = require('axios');
const { execFile } = require('child_process');
const { promisify } = require('util');
const execFileAsync = promisify(execFile);

function parseGithubUrl(raw) {
  if (!raw) return null;
  let u = String(raw).trim();
  u = u.replace(/\.git$/i, '');
  u = u.split('?')[0].split('#')[0];
  u = u.replace(/\/+$/, '');
  const m = u.match(/github\.com\/([^\/]+)\/([^\/]+)/i);
  if (!m) return null;
  return { owner: m[1], repo: m[2] };
}

function normPath(p) {
  return String(p || '')
    .replace(/\\/g, '/')
    .replace(/^\/+/, '')
    .replace(/\/+/g, '/')
    .trim();
}

async function ghRequest(url, token) {
  const headers = {
    'User-Agent': 'XiaoQiBox/1.0',
    Accept: 'application/vnd.github.v3+json'
  };
  if (token) {
    headers.Authorization =
      token.startsWith('Bearer ') || token.startsWith('token ')
        ? token
        : `token ${token}`;
  }
  try {
    const r = await axios.get(url, {
      headers,
      timeout: 30000,
      validateStatus: () => true,
      family: 4
    });
    if (r.status === 403 || r.status === 429) {
      const msg = r.data?.message || '';
      if (
        msg.includes('rate limit') ||
        r.headers['x-ratelimit-remaining'] === '0'
      ) {
        throw new Error(
          'GitHub API 请求过于频繁（限流）。请稍后重试，或在「设置」中填写 GitHub Token。'
        );
      }
      throw new Error('GitHub 拒绝访问 (403)：' + (msg || '可能需要 Token'));
    }
    if (r.status === 404) throw new Error('仓库不存在或为私有（需要 Token）');
    if (r.status >= 400) {
      throw new Error(
        `GitHub API 错误 ${r.status}: ${r.data?.message || ''}`
      );
    }
    return r.data;
  } catch (e) {
    if (e.message && e.message.includes('GitHub')) throw e;
    throw new Error('网络请求失败: ' + e.message);
  }
}

async function getRepoTree(owner, repo, token) {
  const data = await ghRequest(
    `https://api.github.com/repos/${owner}/${repo}/git/trees/HEAD?recursive=1`,
    token
  );
  return data.tree || [];
}

function rawUrl(owner, repo, filePath) {
  const encoded = normPath(filePath)
    .split('/')
    .map(encodeURIComponent)
    .join('/');
  return `https://raw.githubusercontent.com/${owner}/${repo}/HEAD/${encoded}`;
}

async function downloadGithubFile(owner, repo, filePath, token) {
  const fp = normPath(filePath);
  const apiPath = fp.split('/').map(encodeURIComponent).join('/');
  const headers = {
    'User-Agent': 'XiaoQiBox/1.0',
    Accept: 'application/vnd.github.v3+json'
  };
  if (token) {
    headers.Authorization =
      token.startsWith('Bearer ') || token.startsWith('token ')
        ? token
        : `token ${token}`;
  }

  try {
    const r = await axios.get(
      `https://api.github.com/repos/${owner}/${repo}/contents/${apiPath}`,
      {
        headers,
        timeout: 60000,
        validateStatus: () => true,
        family: 4
      }
    );
    if (r.status < 400 && r.data) {
      if (Array.isArray(r.data)) {
        throw new Error('路径是目录不是文件: ' + fp);
      }
      if (r.data.content && (r.data.encoding === 'base64' || !r.data.encoding)) {
        return Buffer.from(String(r.data.content).replace(/\n/g, ''), 'base64').toString(
          'utf-8'
        );
      }
      if (r.data.sha && !r.data.content) {
        const br = await axios.get(
          `https://api.github.com/repos/${owner}/${repo}/git/blobs/${r.data.sha}`,
          {
            headers: { ...headers, Accept: 'application/vnd.github.v3.raw' },
            timeout: 60000,
            validateStatus: () => true,
            family: 4,
            responseType: 'text'
          }
        );
        if (br.status < 400 && br.data) {
          return typeof br.data === 'string' ? br.data : String(br.data);
        }
      }
    }
  } catch (e) {
    if (String(e.message).includes('目录')) throw e;
  }

  const encodedPath = fp.split('/').map(encodeURIComponent).join('/');
  const candidates = [];
  for (const branch of ['main', 'master', 'HEAD']) {
    candidates.push(
      `https://cdn.jsdelivr.net/gh/${owner}/${repo}@${branch}/${encodedPath}`,
      `https://fastly.jsdelivr.net/gh/${owner}/${repo}@${branch}/${encodedPath}`,
      `https://gcore.jsdelivr.net/gh/${owner}/${repo}@${branch}/${encodedPath}`,
      `https://raw.gitmirror.com/${owner}/${repo}/${branch}/${encodedPath}`,
      `https://raw.kgithub.com/${owner}/${repo}/${branch}/${encodedPath}`,
      `https://ghproxy.net/https://raw.githubusercontent.com/${owner}/${repo}/${branch}/${encodedPath}`,
      `https://mirror.ghproxy.com/https://raw.githubusercontent.com/${owner}/${repo}/${branch}/${encodedPath}`,
      `https://gitclone.com/github.com/${owner}/${repo}/raw/${branch}/${encodedPath}`,
      `https://raw.githubusercontent.com/${owner}/${repo}/${branch}/${encodedPath}`
    );
  }

  let lastErr = '';
  for (const url of candidates) {
    try {
      const r = await axios.get(url, {
        timeout: 45000,
        headers: { 'User-Agent': 'XiaoQiBox/1.0' },
        responseType: 'text',
        validateStatus: () => true,
        family: 4
      });
      if (r.status >= 400) {
        lastErr = 'HTTP ' + r.status;
        continue;
      }
      const body = typeof r.data === 'string' ? r.data : String(r.data);
      if (
        body &&
        body.length > 10 &&
        !body.includes('404: Not Found') &&
        !body.includes('Package size exceeded') &&
        !body.includes('Failed to fetch')
      ) {
        return body;
      }
      lastErr = 'empty/invalid';
    } catch (e) {
      lastErr = e.message || String(e);
    }
  }
  throw new Error('下载失败: ' + lastErr);
}

async function importViaGitClone(owner, repo, selectedPaths) {
  const tmp = path.join(__dirname, '../data', 'tmp-gh-' + Date.now());
  fs.mkdirSync(tmp, { recursive: true });

  const cloneUrls = [
    `https://ghproxy.net/https://github.com/${owner}/${repo}.git`,
    `https://mirror.ghproxy.com/https://github.com/${owner}/${repo}.git`,
    `https://gitclone.com/github.com/${owner}/${repo}.git`,
    `https://github.com.cnpmjs.org/${owner}/${repo}.git`,
    `https://hub.fastgit.xyz/${owner}/${repo}.git`,
    `https://github.com/${owner}/${repo}.git`
  ];

  let cloned = false;
  let lastErr = '';
  for (const url of cloneUrls) {
    try {
      await execFileAsync(
        'git',
        ['clone', '--depth', '1', '--single-branch', url, tmp],
        {
          timeout: 180000,
          env: { ...process.env, GIT_TERMINAL_PROMPT: '0', GIT_HTTP_LOW_SPEED_LIMIT: '1000', GIT_HTTP_LOW_SPEED_TIME: '30' }
        }
      );
      cloned = true;
      break;
    } catch (e) {
      lastErr = e.stderr || e.message || String(e);
      try {
        fs.rmSync(tmp, { recursive: true, force: true });
      } catch (_) {}
      fs.mkdirSync(tmp, { recursive: true });
    }
  }

  if (!cloned) {
    try {
      fs.rmSync(tmp, { recursive: true, force: true });
    } catch (_) {}
    throw new Error('git clone 失败: ' + String(lastErr).slice(0, 200));
  }

  const want = selectedPaths && selectedPaths.length
    ? new Set(selectedPaths.map((p) => normPath(p)))
    : null;
  const wantNames =
    want &&
    new Set(
      [...want].map((p) => {
        const parts = p.split('/');
        return parts[parts.length - 1];
      })
    );

  const results = [];
  function walk(dir, rel) {
    let entries;
    try {
      entries = fs.readdirSync(dir, { withFileTypes: true });
    } catch (_) {
      return;
    }
    for (const ent of entries) {
      if (ent.name === '.git') continue;
      const full = path.join(dir, ent.name);
      const r = rel ? rel + '/' + ent.name : ent.name;
      if (ent.isDirectory()) {
        walk(full, r);
      } else if (/\.(js|py)$/i.test(ent.name)) {
        const nr = normPath(r);
        if (want) {
          const hit =
            want.has(nr) ||
            want.has(ent.name) ||
            (wantNames && wantNames.has(ent.name));
          if (!hit) continue;
        }
        try {
          const code = fs.readFileSync(full, 'utf-8');
          if (code && code.length > 5) {
            results.push({ path: nr, name: ent.name, code });
          }
        } catch (_) {}
      }
    }
  }
  walk(tmp, '');
  try {
    fs.rmSync(tmp, { recursive: true, force: true });
  } catch (_) {}
  return results;
}

module.exports = {
  parseGithubUrl,
  ghRequest,
  getRepoTree,
  rawUrl,
  downloadGithubFile,
  importViaGitClone,
  normPath
};
