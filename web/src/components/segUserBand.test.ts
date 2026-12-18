import { describe, expect, test } from "bun:test";
import type { Block } from "../types";
import { mergeConsecutiveTextBlocks } from "./SegView";

function blk(p: Partial<Block>): Block {
  return { Kind: "text", Text: "", ToolID: "", Name: "", Args: "", IsErr: false, ...p };
}
const text = (t: string) => blk({ Kind: "text", Text: t });
const image = (id: string) => blk({ Kind: "image", Text: "", Name: id, Args: "image/png" });

describe("mergeConsecutiveTextBlocks", () => {
  test("408 回归：28 个单行 text 块拼成一块，整条色带才能折叠", () => {
    const blocks = Array.from({ length: 28 }, (_, i) => text(`line-${i}`));
    const keys = blocks.map((_, i) => `k${i}`);
    const out = mergeConsecutiveTextBlocks(blocks, keys);
    expect(out.length).toBe(1);
    expect(out[0].block.Kind).toBe("text");
    expect(out[0].key).toBe("k0");
    expect(out[0].block.Text.split("\n\n").length).toBe(28);
  });
  test("图片打断合并，图文混排顺序不变", () => {
    const blocks = [text("a"), text("b"), image("att1"), text("c")];
    const keys = ["k0", "k1", "k2", "k3"];
    const out = mergeConsecutiveTextBlocks(blocks, keys);
    expect(out.length).toBe(3);
    expect(out[0].block.Kind).toBe("text");
    expect(out[0].block.Text).toBe("a\n\nb");
    expect(out[1].block.Kind).toBe("image");
    expect(out[2].block.Kind).toBe("text");
    expect(out[2].block.Text).toBe("c");
  });
  test("纯空白 text 块丢弃且不断开合并", () => {
    const blocks = [text("a"), text("   "), text("b")];
    const out = mergeConsecutiveTextBlocks(blocks, ["k0", "k1", "k2"]);
    expect(out.length).toBe(1);
    expect(out[0].block.Text).toBe("a\n\nb");
  });
});
