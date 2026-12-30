// 英文译文 · 工作区只读文件浏览域（WorkspaceFiles / FilePane / 路径 chip）。
// 键 = 中文原文（t() 第一参），插值占位符 {name} 两边必须一致。
const dict: Record<string, string> = {
  "新建或浏览": "New or browse",
  "工作区文件": "Workspace files",
  "从左侧选择文件查看": "Select a file on the left to preview",
  "调整文件树宽度": "Resize file tree",
  "此目录为空": "This folder is empty",
  "文件": "Files",
  "查看文件": "View file",
  "打开文件 {path}": "Open file {path}",
  "打开文件 {path} · 第 {line} 行": "Open file {path} · line {line}",
  "打开文件 {path} · 第 {line}–{endLine} 行": "Open file {path} · lines {line}–{endLine}",
  "渲染": "Rendered",
  "源码": "Source",
  "下载文件": "Download file",
  "文件过大，无法预览（{size}）": "File is too large to preview ({size})",
  "二进制文件，无法预览": "Binary file — cannot preview",
  "先选一个 Thread，再查看工作区文件": "Select a Thread first to browse its workspace files",
  "找不到文件或目录：{path}": "File or folder not found: {path}",
  "只能打开用户家目录或临时目录内的路径：{path}": "Only paths inside your home or temp directory can be opened: {path}",
  "无法打开 {path}：{msg}": "Cannot open {path}: {msg}",
};

export default dict;
