// 语言切换：整页只有两份静态内容（data-lang="zh" / "en"），这里只按偏好显隐。
// 没存过偏好时跟浏览器语言走（中文优先），选过就记 localStorage。
const KEY = "ta-lang";
const blocks = document.querySelectorAll("[data-lang]");

function apply(lang) {
	document.documentElement.lang = lang === "en" ? "en" : "zh-CN";
	document.title =
		lang === "en"
			? "TreeAgent (ta) — self-hosted, browser-based coding agent harness"
			: "TreeAgent (ta) — 自托管、浏览器里的编码 Agent 调度台";
	for (const block of blocks) block.hidden = block.dataset.lang !== lang;
}

function initial() {
	const saved = localStorage.getItem(KEY);
	if (saved === "zh" || saved === "en") return saved;
	return (navigator.language || "zh").toLowerCase().startsWith("zh") ? "zh" : "en";
}

apply(initial());

for (const btn of document.querySelectorAll("[data-set-lang]")) {
	btn.addEventListener("click", () => {
		const lang = btn.dataset.setLang === "en" ? "en" : "zh";
		localStorage.setItem(KEY, lang);
		apply(lang);
	});
}
