#!/usr/bin/env node
// 生成 web/public 图标族（PNG / ICO / webmanifest）、更新 index.html 图标链接，
// 并重生成 cmd/tree/trayicon.png。纯 Node stdlib：RGBA8 + zlib.deflateSync + CRC32。
// 唯一网格与色源为 ./brand-grid.mjs；所有缩放均为整数倍最近邻，不糊边。
import { readFileSync, writeFileSync } from "node:fs";
import { deflateSync } from "node:zlib";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { OAK_BRAND, PALETTE, TRUNK_TOP, appIconRGBA } from "./brand-grid.mjs";

const ROOT = resolve(dirname(fileURLToPath(import.meta.url)), "..");
const PUBLIC = join(ROOT, "web", "public");

const CRC_TABLE = (() => {
  const t = new Uint32Array(256);
  for (let n = 0; n < 256; n++) {
    let c = n;
    for (let k = 0; k < 8; k++) c = c & 1 ? 0xedb88320 ^ (c >>> 1) : c >>> 1;
    t[n] = c >>> 0;
  }
  return t;
})();

export function crc32(buf) {
  let c = 0xffffffff;
  for (const b of buf) c = CRC_TABLE[(c ^ b) & 0xff] ^ (c >>> 8);
  return (c ^ 0xffffffff) >>> 0;
}

function pngChunk(type, data) {
  const len = Buffer.alloc(4);
  len.writeUInt32BE(data.length, 0);
  const body = Buffer.concat([Buffer.from(type, "ascii"), data]);
  const crc = Buffer.alloc(4);
  crc.writeUInt32BE(crc32(body), 0);
  return Buffer.concat([len, body, crc]);
}

export function encodePNG(width, height, rgba) {
  const src = Buffer.from(rgba.buffer, rgba.byteOffset, rgba.byteLength);
  if (src.length !== width * height * 4) throw new Error("RGBA 缓冲尺寸不匹配");
  const stride = width * 4;
  const raw = Buffer.alloc((stride + 1) * height);
  for (let y = 0; y < height; y++) {
    raw[y * (stride + 1)] = 0; // filter None
    src.copy(raw, y * (stride + 1) + 1, y * stride, (y + 1) * stride);
  }
  const ihdr = Buffer.alloc(13);
  ihdr.writeUInt32BE(width, 0);
  ihdr.writeUInt32BE(height, 4);
  ihdr[8] = 8; // bit depth
  ihdr[9] = 6; // truecolor + alpha
  ihdr[10] = 0;
  ihdr[11] = 0;
  ihdr[12] = 0;
  return Buffer.concat([
    Buffer.from([0x89, 0x50, 0x4e, 0x47, 0x0d, 0x0a, 0x1a, 0x0a]),
    pngChunk("IHDR", ihdr),
    pngChunk("IDAT", deflateSync(raw, { level: 9 })),
    pngChunk("IEND", Buffer.alloc(0)),
  ]);
}

export class Canvas {
  constructor(width, height, fill = null) {
    this.w = width;
    this.h = height;
    this.buf = Buffer.alloc(width * height * 4);
    if (fill) this.fillRect(0, 0, width, height, fill);
  }

  fillRect(x, y, w, h, hex, a = 255) {
    const r = parseInt(hex.slice(1, 3), 16);
    const g = parseInt(hex.slice(3, 5), 16);
    const b = parseInt(hex.slice(5, 7), 16);
    for (let yy = y; yy < y + h; yy++) {
      if (yy < 0 || yy >= this.h) continue;
      for (let xx = x; xx < x + w; xx++) {
        if (xx < 0 || xx >= this.w) continue;
        const i = (yy * this.w + xx) * 4;
        this.buf[i] = r;
        this.buf[i + 1] = g;
        this.buf[i + 2] = b;
        this.buf[i + 3] = a;
      }
    }
  }

  blit(gridSize, gridRGBA, ox, oy, scale) {
    for (let y = 0; y < gridSize; y++) {
      for (let x = 0; x < gridSize; x++) {
        const si = (y * gridSize + x) * 4;
        const a = gridRGBA[si + 3];
        if (a === 0) continue;
        const r = gridRGBA[si], g = gridRGBA[si + 1], b = gridRGBA[si + 2];
        for (let dy = 0; dy < scale; dy++) {
          const yy = oy + y * scale + dy;
          if (yy < 0 || yy >= this.h) continue;
          for (let dx = 0; dx < scale; dx++) {
            const xx = ox + x * scale + dx;
            if (xx < 0 || xx >= this.w) continue;
            const di = (yy * this.w + xx) * 4;
            this.buf[di] = r;
            this.buf[di + 1] = g;
            this.buf[di + 2] = b;
            this.buf[di + 3] = a;
          }
        }
      }
    }
    return this;
  }

  png() {
    return encodePNG(this.w, this.h, this.buf);
  }
}

/** ICO 容器：16 + 32 两项，每项直接存 PNG（Vista+ 标准）。 */
function ico(images) {
  const entries = images.map(({ size, png }) => ({ size, png }));
  const head = Buffer.alloc(6 + entries.length * 16);
  head.writeUInt16LE(0, 0);
  head.writeUInt16LE(1, 2); // type = icon
  head.writeUInt16LE(entries.length, 4);
  let offset = head.length;
  entries.forEach((e, i) => {
    const p = 6 + i * 16;
    head[p] = e.size === 256 ? 0 : e.size;
    head[p + 1] = e.size === 256 ? 0 : e.size;
    head[p + 2] = 0; // color count
    head[p + 3] = 0; // reserved
    head.writeUInt16LE(1, p + 4); // planes
    head.writeUInt16LE(32, p + 6); // bpp
    head.writeUInt32LE(e.png.length, p + 8);
    head.writeUInt32LE(offset, p + 12);
    offset += e.png.length;
  });
  return Buffer.concat([head, ...entries.map((e) => e.png)]);
}

/** 托盘图标：oak-brand 冠部（rows 0..11, cols 2..13，去树干）5× → 60×60 居中 64×64 透明底。 */
function trayIconPNG() {
  const scale = 5;
  const c = new Canvas(64, 64);
  const crown = PALETTE.light.crown;
  for (let y = 0; y < TRUNK_TOP; y++) {
    for (let x = 2; x < 14; x++) {
      const ch = OAK_BRAND[y][x];
      if (ch === ".") continue;
      c.fillRect(2 + (x - 2) * scale, 2 + y * scale, scale, scale, crown[ch]);
    }
  }
  return c.png();
}

function updateIndexHTML() {
  const path = join(PUBLIC, "..", "index.html");
  let html = readFileSync(path, "utf8");
  const anchor = '    <link rel="icon" type="image/svg+xml" href="/favicon.svg" />\n';
  if (!html.includes(anchor)) throw new Error("web/index.html 缺少 SVG favicon link 锚点");
  const additions = [
    '    <link rel="icon" type="image/png" sizes="32x32" href="/favicon-32.png" />',
    '    <link rel="apple-touch-icon" sizes="180x180" href="/apple-touch-icon.png" />',
    '    <link rel="manifest" href="/site.webmanifest" />',
  ].join("\n") + "\n";
  for (const line of additions.trim().split("\n")) {
    if (html.includes(line.trim())) return; // 幂等
  }
  html = html.replace(anchor, anchor + additions);
  writeFileSync(path, html, "utf8");
}

function main() {
  const { size, buf } = appIconRGBA();
  const write = (name, data) => writeFileSync(join(PUBLIC, name), data);
  const pngAt = (px) => {
    const scale = Math.floor(px / size);
    if (scale * size !== px) throw new Error(`${px} 不是 ${size} 的整数倍`);
    return new Canvas(px, px).blit(size, buf, 0, 0, scale).png();
  };

  write("favicon-16.png", pngAt(16));
  write("favicon-32.png", pngAt(32));
  write("icon-192.png", pngAt(192));
  write("icon-512.png", pngAt(512));

  // 180 / 16 非整数：整数倍 11（176×176）居中于 180×180 不透明 #0e1310 底，无小数缩放
  const apple = new Canvas(180, 180, PALETTE.ink);
  apple.blit(size, buf, 2, 2, 11);
  write("apple-touch-icon.png", apple.png());

  const png16 = readFileSync(join(PUBLIC, "favicon-16.png"));
  const png32 = readFileSync(join(PUBLIC, "favicon-32.png"));
  write("favicon.ico", ico([{ size: 16, png: png16 }, { size: 32, png: png32 }]));

  const manifest = {
    name: "TreeAgent (tree)",
    short_name: "tree",
    description: "TreeAgent (tree): self-hosted browser coding agent harness",
    start_url: "/",
    display: "standalone",
    background_color: PALETTE.ink,
    theme_color: PALETTE.paper,
    icons: [
      { src: "/icon-192.png", sizes: "192x192", type: "image/png" },
      { src: "/icon-512.png", sizes: "512x512", type: "image/png" },
    ],
  };
  write("site.webmanifest", JSON.stringify(manifest, null, 2) + "\n");

  writeFileSync(join(ROOT, "cmd", "tree", "trayicon.png"), trayIconPNG());
  updateIndexHTML();
}

if (process.argv[1] && import.meta.url === `file://${resolve(process.argv[1])}`) {
  main();
}
