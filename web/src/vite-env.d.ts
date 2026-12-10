/// <reference types="vite/client" />

// 最小单测走 bun test：tsc 只做类型检查，运行时由 bun 提供真实实现。
declare module "bun:test";
