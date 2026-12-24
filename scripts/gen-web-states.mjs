// 生成官网状态对照表的 4 棵像素树 SVG（复刻 web/src/components/PixelTree.tsx 的
// 网格与明暗规则，配色取 tokens.css 浅色档）。输出到 workers/web/public/brand/states/；
// 改网格或配色后重跑本脚本。
import { mkdirSync, writeFileSync } from "node:fs";

const MASKS = {
	sprout: {
		trunkTop: 6,
		seed: 11,
		fruit: [[2, 2], [5, 3], [3, 5]],
		rows: [
			"........",
			"...##...",
			"..####..",
			".#####..",
			"..####..",
			"...##...",
			"....#...",
			"....#...",
		],
	},
	sapling: {
		trunkTop: 8,
		seed: 22,
		fruit: [[2, 3], [6, 4], [4, 6]],
		rows: [
			"...###....",
			"..#####...",
			".#######..",
			".###.###..",
			"#########.",
			".###.###..",
			".#######..",
			"..#####...",
			"....#.....",
			"....#.....",
			"....#.....",
		],
	},
	oak: {
		trunkTop: 12,
		seed: 33,
		fruit: [[5, 4], [10, 6], [7, 9]],
		rows: [
			".......##.......",
			"......####......",
			".....######.....",
			"....########....",
			"....########....",
			"...##########...",
			"...##########...",
			"...##########...",
			"....########....",
			"....########....",
			".....######.....",
			"......####......",
			".......##.......",
			".......##.......",
			".......##.......",
			".......##.......",
		],
	},
};

const PALETTE = {
	leafHi: "#7aa87f",
	leaf: "#4c7a57",
	leafLo: "#35563d",
	woodHi: "#8a6d4a",
	wood: "#6b5238",
	woodLo: "#4a3a28",
	fruit: "#e6a700",
};

function hash(x, y, seed) {
	let n = Math.imul(x, 73856093) ^ Math.imul(y, 19349663) ^ Math.imul(seed, 83492791);
	n ^= n >>> 13;
	n = Math.imul(n, 1274126177);
	n ^= n >>> 16;
	return (n >>> 0) / 4294967295;
}

function build(kind, state) {
	const { rows, trunkTop, fruit, seed } = MASKS[kind];
	const h = rows.length;
	const w = rows[0].length;
	const solid = (x, y) => rows[y]?.[x] === "#";
	const span = new Map();
	for (let y = trunkTop; y < h; y++) {
		let min = -1;
		let max = -1;
		for (let x = 0; x < w; x++) {
			if (!solid(x, y)) continue;
			if (min < 0) min = x;
			max = x;
		}
		if (min >= 0) span.set(y, { min, max });
	}
	const leafFill = (x, y) => {
		const r = hash(x, y, seed);
		const lit = (1 - x / w) * 0.45 + (1 - y / trunkTop) * 0.35;
		const edge = !solid(x - 1, y) || !solid(x + 1, y) || !solid(x, y - 1) || !solid(x, y + 1);
		if (edge && r < 0.75) return PALETTE.leafLo;
		if (r < 0.18 + lit * 0.1) return PALETTE.leafLo;
		if (r > 0.86 - lit * 0.22) return PALETTE.leafHi;
		return PALETTE.leaf;
	};
	const woodFill = (x, y) => {
		const s = span.get(y);
		if (s === undefined || s.min === s.max) return PALETTE.wood;
		if (x === s.min) return PALETTE.woodHi;
		if (x === s.max) return PALETTE.woodLo;
		return PALETTE.wood;
	};
	const px = [];
	for (let y = 0; y < h; y++) {
		for (let x = 0; x < w; x++) {
			if (!solid(x, y)) continue;
			const isTrunk = y >= trunkTop;
			if (state === "bare" && !isTrunk && y < trunkTop - 2) continue;
			px.push({
				x,
				y,
				fill: isTrunk || state === "bare" ? woodFill(x, y) : leafFill(x, y),
			});
		}
	}
	if (state === "fruit") for (const [x, y] of fruit) px.push({ x, y, fill: PALETTE.fruit });
	const size = 8;
	const rects = px
		.map((p) => `<rect x="${p.x * size}" y="${p.y * size}" width="${size}" height="${size}" fill="${p.fill}"/>`)
		.join("");
	return `<svg xmlns="http://www.w3.org/2000/svg" width="${w * size}" height="${h * size}" viewBox="0 0 ${w * size} ${h * size}" shape-rendering="crispEdges">${rects}</svg>\n`;
}

const out = "workers/web/public/brand/states";
mkdirSync(out, { recursive: true });
for (const [name, kind, state] of [
	["pending", "sprout", "normal"],
	["running", "sapling", "normal"],
	["succeeded", "oak", "fruit"],
	["failed", "oak", "bare"],
]) {
	writeFileSync(`${out}/${name}.svg`, build(kind, state));
	console.log(`${name}.svg`);
}
