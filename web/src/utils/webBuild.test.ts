import { describe, expect, test } from "bun:test";
import { isChunkLoadError } from "./webBuild";

describe("isChunkLoadError", () => {
  test("识别动态 import / chunk 失败的常见文案", () => {
    for (const msg of [
      "Failed to fetch dynamically imported module: http://127.0.0.1:3417/assets/TerminalView-CKEpZEeP.js",
      "Importing a module script failed.",
      "error loading dynamically imported module",
      "ChunkLoadError: Loading chunk 3 failed.",
    ]) {
      expect(isChunkLoadError(msg)).toBe(true);
    }
  });

  test("普通渲染异常不误判为 chunk 失败", () => {
    expect(isChunkLoadError("Cannot read properties of undefined")).toBe(false);
  });
});
