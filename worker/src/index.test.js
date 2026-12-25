// 回归：桌面版在线更新必然 404。pickRelease 把资产 URL 改写成同域 /download/<tag>/<asset>，
// 而旧白名单 ASSET_RE 只认 CLI 裸二进制名，桌面归档（TreeAgent-*）全被 handleDownload 拒掉。
import { describe, expect, test } from "bun:test";
import { isAllowedDownloadAsset } from "./index.js";

// 与 .github/workflows/release.yml 里实际 gh release upload 的清单保持一致。
const RELEASE_DESKTOP_ASSETS = [
  "TreeAgent-darwin-arm64.zip",
  "TreeAgent-darwin-amd64.zip",
  "TreeAgent-linux-amd64.tar.gz",
  "TreeAgent-windows-amd64.zip",
];
const RELEASE_CLI_ASSETS = [
  "tree-darwin-arm64",
  "tree-darwin-amd64",
  "tree-linux-amd64",
  "tree-windows-amd64.exe",
];

describe("isAllowedDownloadAsset", () => {
  test("放行 release 里真实存在的桌面归档与 CLI 资产", () => {
    for (const name of [...RELEASE_DESKTOP_ASSETS, ...RELEASE_CLI_ASSETS, "checksums.txt"]) {
      expect(isAllowedDownloadAsset(name)).toBe(true);
    }
  });

  test("拒绝白名单外的资产名，不成为开放代理", () => {
    const rejected = [
      "../x",
      "TreeAgent-evil.zip",
      "foo",
      "tree-linux", // 缺 arch
      "tree-x",
      "TreeAgent-darwin-arm64.tar.xz",
      "TreeAgent-darwin-riscv64.zip", // arch 不在枚举内
      "TreeAgent-freebsd-amd64.zip", // goos 不在枚举内
      "checksums.txt.sig",
      "tree-darwin-arm64.zip.bak",
      "",
    ];
    for (const name of rejected) {
      expect(isAllowedDownloadAsset(name)).toBe(false);
    }
  });

  test("非字符串输入安全拒绝", () => {
    expect(isAllowedDownloadAsset(undefined)).toBe(false);
    expect(isAllowedDownloadAsset(null)).toBe(false);
  });
});
