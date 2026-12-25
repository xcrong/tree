// tree 的在线更新清单、资产代理、安装入口与官网静态站入口（单一 Worker，域名 tree.xcrong.me）。
//
// 静态站文件在 public/（assets）：命中的路径由 assets 直接回，不运行本脚本；只有未命中资产的
// 请求才进这里。本脚本只处理更新路由，其余一律交回 assets（含 404.html）：
//
// /latest：把 GitHub releases/latest 裁成 updater 解码需要的子集（internal/updater
// ReleaseInfo），并把 assets[].browser_download_url 改写成同域 /download/<tag>/<asset>。
// /download/<tag>/<asset>：白名单资产名后从 github.com release 下载地址流式透传（不缓冲）；
// <tag> 可用 latest 别名（安装脚本不知道 tag，直接对 releases/latest/download）。
// /tools/<tool>/<tag>/<asset>：受管搜索工具 fd / rg / ast-grep 的 release 资产镜像。
// /install.sh、/install.ps1（/install 别名 = install.sh）：透传仓库 main 分支上的安装脚本
// 原文，脚本本身也走这层边缘缓存，不必直连 raw.githubusercontent.com。
// cloudflare.config.ts 里 cache.enabled=true 时，带 Cache-Control 的响应被 Workers Cache
// 边缘缓存：命中时 Cloudflare 直接回响应、不运行本脚本，也就不再打 GitHub（匿名 API 配额
// 60 次/小时/IP 会被共享出口打爆；Worker 出口同样在打，所以清单请求带 GITHUB_TOKEN）。
const RELEASE_API = "https://api.github.com/repos/xcrong/tree/releases/latest";
const DOWNLOAD_BASE = "https://github.com/xcrong/tree/releases/download";
const LATEST_DOWNLOAD_BASE = "https://github.com/xcrong/tree/releases/latest/download";
const RAW_SCRIPTS_BASE = "https://raw.githubusercontent.com/xcrong/tree/main/scripts";
const GITHUB_BASE = "https://github.com";
// 安装脚本路径 → 文件名固定映射（防被当成任意 URL 的开放代理）。
const SCRIPTS = { "/install": "install.sh", "/install.sh": "install.sh", "/install.ps1": "install.ps1" };
const UA = "TreeAgent-Updater-Proxy";
const CACHE_CONTROL = "public, max-age=600, stale-while-revalidate=300";
const DOWNLOAD_CACHE_CONTROL = "public, max-age=86400"; // 资产 URL 带 tag，内容不可变
const LATEST_DOWNLOAD_CACHE_CONTROL = "public, max-age=300"; // latest 是移动目标，只能短缓存
const SCRIPT_CACHE_CONTROL = "public, max-age=300"; // 脚本改动 5 分钟内生效

// 只放行 release 里真实存在的资产命名（防被当成任意 URL 的开放代理）。
const TAG_RE = /^[A-Za-z0-9][A-Za-z0-9._-]*$/;
const CLI_ASSET_RE = /^tree-[a-z0-9]+-[a-z0-9]+(\.exe)?$/;
// 桌面归档名由 release.yml 的发版步骤固定产出，枚举 goos/goarch 而非泛化 `<x>-<y>.zip`，
// 否则 TreeAgent-evil.zip 之类也会被放行。
const DESKTOP_ASSET_RE = /^TreeAgent-(?:darwin|linux|windows)-(?:arm64|amd64)\.(?:zip|tar\.gz)$/;

// isAllowedDownloadAsset 是 /download 路径的唯一准入判定：只认 CLI 裸二进制、桌面归档、校验和。
export function isAllowedDownloadAsset(name) {
  if (typeof name !== "string" || name.length === 0) return false;
  return name === "checksums.txt" || CLI_ASSET_RE.test(name) || DESKTOP_ASSET_RE.test(name);
}

// 受管搜索工具（fd / ripgrep / ast-grep）的 release 资产镜像（国内直连 GitHub 慢/不稳）：
// 仓库固定 + tag 与资产名双白名单，白名单外一律 404，不做任意 URL 代理。
const TARGET = "(?:x86_64|aarch64)-(?:apple-darwin|unknown-linux-musl|pc-windows-msvc)";
const TOOLS = {
  fd: {
    repo: "sharkdp/fd",
    tag: /^v\d+\.\d+\.\d+$/,
    asset: new RegExp(`^fd-v\\d+\\.\\d+\\.\\d+-${TARGET}\\.(?:tar\\.gz|zip)$`),
  },
  rg: {
    repo: "BurntSushi/ripgrep",
    tag: /^\d+\.\d+\.\d+$/,
    asset: new RegExp(`^ripgrep-\\d+\\.\\d+\\.\\d+-${TARGET}\\.(?:tar\\.gz|zip)$`),
  },
  "ast-grep": {
    repo: "ast-grep/ast-grep",
    tag: /^\d+\.\d+\.\d+$/,
    asset: new RegExp(`^app-${TARGET}\\.zip$`),
  },
};

const text = (body, status, extra = {}) =>
  new Response(body, {
    status,
    headers: { "Content-Type": "text/plain; charset=utf-8", "Cache-Control": "no-store", ...extra },
  });

const errorJSON = (message, status) =>
  new Response(JSON.stringify({ message }), {
    status,
    headers: { "Content-Type": "application/json; charset=utf-8", "Cache-Control": "no-store" },
  });

function pickRelease(rel, origin) {
  const tag = encodeURIComponent(rel.tag_name ?? "");
  return {
    tag_name: rel.tag_name ?? "",
    name: rel.name ?? "",
    body: rel.body ?? "",
    html_url: rel.html_url ?? "",
    published_at: rel.published_at ?? "",
    prerelease: Boolean(rel.prerelease),
    draft: Boolean(rel.draft),
    assets: (rel.assets ?? []).map((a) => ({
      name: a.name ?? "",
      browser_download_url: `${origin}/download/${tag}/${encodeURIComponent(a.name ?? "")}`,
      size: a.size ?? 0,
    })),
  };
}

// ETag 由裁好的响应体算（与 GitHub 原 ETag 无关）：内容没变才 304，避免误命中。
async function etagOf(body) {
  const digest = await crypto.subtle.digest("SHA-256", new TextEncoder().encode(body));
  const hex = [...new Uint8Array(digest)]
    .slice(0, 16)
    .map((b) => b.toString(16).padStart(2, "0"))
    .join("");
  return `W/"tree-release-${hex}"`;
}

async function handleLatest(request, env, origin) {
  const headers = { Accept: "application/vnd.github+json", "User-Agent": UA };
  if (env.GITHUB_TOKEN) headers.Authorization = `Bearer ${env.GITHUB_TOKEN}`;

  let upstream;
  try {
    upstream = await fetch(RELEASE_API, { headers });
  } catch (e) {
    // 不打 5xx 缓存，交给调用方回退直连 GitHub。
    return errorJSON(`上游不可达：${e}`, 502);
  }
  if (!upstream.ok) {
    // 带上游原因（GitHub 限流只在 body 里说），但不缓存，交给调用方回退直连。
    const detail = (await upstream.text()).replace(/\s+/g, " ").slice(0, 160);
    return errorJSON(`GitHub API 返回 ${upstream.status}${detail ? `：${detail}` : ""}`, 502);
  }

  const body = JSON.stringify(pickRelease(await upstream.json(), origin));
  return new Response(request.method === "HEAD" ? null : body, {
    headers: {
      "Content-Type": "application/json; charset=utf-8",
      "Cache-Control": CACHE_CONTROL,
      ETag: await etagOf(body),
    },
  });
}

async function handleDownload(request, pathname) {
  const parts = pathname.split("/"); // ["", "download", tag, asset]
  if (parts.length !== 4) return text("not found\n", 404);
  const tag = decodeURIComponent(parts[2]);
  const asset = decodeURIComponent(parts[3]);
  const latest = tag === "latest";
  if ((!latest && !TAG_RE.test(tag)) || !isAllowedDownloadAsset(asset)) return text("not found\n", 404);

  const source = latest ? `${LATEST_DOWNLOAD_BASE}/${asset}` : `${DOWNLOAD_BASE}/${tag}/${asset}`;
  return proxyAsset(request, source, latest ? LATEST_DOWNLOAD_CACHE_CONTROL : DOWNLOAD_CACHE_CONTROL);
}

// handleTool 透传受管工具（fd/rg/ast-grep）的 release 资产：/tools/<tool>/<tag>/<asset>。
async function handleTool(request, pathname) {
  const parts = pathname.split("/"); // ["", "tools", tool, tag, asset]
  if (parts.length !== 5) return text("not found\n", 404);
  const tool = decodeURIComponent(parts[2]);
  const tag = decodeURIComponent(parts[3]);
  const asset = decodeURIComponent(parts[4]);
  const spec = Object.hasOwn(TOOLS, tool) ? TOOLS[tool] : null;
  if (!spec || !spec.tag.test(tag) || !spec.asset.test(asset)) return text("not found\n", 404);

  const source = `${GITHUB_BASE}/${spec.repo}/releases/download/${tag}/${asset}`;
  return proxyAsset(request, source, DOWNLOAD_CACHE_CONTROL);
}

// proxyAsset 流式透传 GitHub release 资产（不整体缓冲：34MB 二进制不占 Worker 内存/CPU）。
async function proxyAsset(request, source, cacheControl) {
  let upstream;
  try {
    upstream = await fetch(source, {
      redirect: "follow",
      headers: { "User-Agent": UA },
    });
  } catch (e) {
    return text(`下载上游不可达：${e}\n`, 502);
  }
  if (!upstream.ok) {
    // 资产不存在按 404 透传，其余按 502；都不缓存。
    return text(`下载上游返回 ${upstream.status}\n`, upstream.status === 404 ? 404 : 502);
  }

  const headers = new Headers({
    "Content-Type": upstream.headers.get("Content-Type") ?? "application/octet-stream",
    "Cache-Control": cacheControl,
  });
  const len = upstream.headers.get("Content-Length");
  if (len) headers.set("Content-Length", len);
  return new Response(request.method === "HEAD" ? null : upstream.body, { status: 200, headers });
}

// handleScript 透传安装脚本原文（上游取仓库 main 分支，边缘缓存命中时不打 GitHub）。
async function handleScript(request, name) {
  let upstream;
  try {
    upstream = await fetch(`${RAW_SCRIPTS_BASE}/${name}`, { headers: { "User-Agent": UA } });
  } catch (e) {
    return text(`脚本上游不可达：${e}\n`, 502);
  }
  if (!upstream.ok) return text(`脚本上游返回 ${upstream.status}\n`, upstream.status === 404 ? 404 : 502);

  const body = await upstream.text();
  return new Response(request.method === "HEAD" ? null : body, {
    headers: {
      "Content-Type": name.endsWith(".ps1")
        ? "text/plain; charset=utf-8"
        : "text/x-shellscript; charset=utf-8",
      "Cache-Control": SCRIPT_CACHE_CONTROL,
    },
  });
}

export default {
  async fetch(request, env) {
    const url = new URL(request.url);
    const { pathname } = url;
    if (pathname === "/healthz") return text("ok\n", 200);
    const script = Object.hasOwn(SCRIPTS, pathname) ? SCRIPTS[pathname] : "";
    const updateRoute =
      pathname === "/latest" ||
      pathname.startsWith("/download/") ||
      pathname.startsWith("/tools/") ||
      script;
    // 其余路径（含 assets 未命中的路径）交回静态站：notFoundHandling: 404-page 会给 404.html。
    if (!updateRoute) return env.ASSETS.fetch(request);
    if (request.method !== "GET" && request.method !== "HEAD") {
      return text("method not allowed\n", 405, { Allow: "GET, HEAD" });
    }
    if (pathname === "/latest") return handleLatest(request, env, url.origin);
    if (script) return handleScript(request, script);
    if (pathname.startsWith("/tools/")) return handleTool(request, pathname);
    return handleDownload(request, pathname);
  },
};
