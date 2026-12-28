// 英文译文总表：按域分文件（每域守 <1000 行红线），键 = t() 第一参的中文原文，必须与原文字面完全一致。
// 每域只收本域用到的键；跨域出现同 key 必须译文一致（bun scripts/check-i18n.mjs 会报缺失与冲突）。
import common from "./en/common";
import shell from "./en/shell";
import feed from "./en/feed";
import settings from "./en/settings";
import git from "./en/git";
import comments from "./en/comments";
import btw from "./en/btw";
import folders from "./en/folders";
import files from "./en/files";

const en: Record<string, string> = { ...common, ...shell, ...feed, ...settings, ...git, ...comments, ...btw, ...folders, ...files };

export default en;
