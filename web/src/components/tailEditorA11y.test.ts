import { describe, expect, test } from "bun:test";
import { editorComboboxAttrs, menuOptionId, releaseMenuA11y, setMenuA11y, type A11yElement } from "./tailEditorA11y";

// 假元素只带回属性三件套：A11yElement 是结构化类型，纯逻辑无需真 DOM 即可锁行为。
function fakeEl(): { el: A11yElement; attrs: Map<string, string> } {
  const attrs = new Map<string, string>();
  return {
    attrs,
    el: {
      setAttribute: (name: string, value: string) => {
        attrs.set(name, value);
      },
      removeAttribute: (name: string) => {
        attrs.delete(name);
      },
      getAttribute: (name: string) => attrs.get(name) ?? null,
    },
  };
}

describe("editorComboboxAttrs", () => {
  test("静态 combobox 语义齐备，无菜单时 expanded 默认 false", () => {
    const attrs = editorComboboxAttrs("help-1");
    // class 是 streamClasses 的 tailEditor 常量：标记类 tail-editor + 工具类串。
    expect(attrs.class.startsWith("tail-editor ")).toBe(true);
    expect({ ...attrs, class: "tail-editor" }).toEqual({
      class: "tail-editor",
      "aria-label": "Thread 编辑器",
      role: "combobox",
      "aria-autocomplete": "list",
      "aria-haspopup": "listbox",
      "aria-expanded": "false",
      "aria-describedby": "help-1",
    });
  });
});

describe("setMenuA11y / releaseMenuA11y", () => {
  test("打开时写齐三属性，高亮项为空则不留指向不存在节点的 activedescendant", () => {
    const { el, attrs } = fakeEl();
    setMenuA11y(el, "lb", menuOptionId("lb", 0));
    expect(attrs.get("aria-expanded")).toBe("true");
    expect(attrs.get("aria-controls")).toBe("lb");
    expect(attrs.get("aria-activedescendant")).toBe("lb-opt-0");
    setMenuA11y(el, "lb", null);
    expect(attrs.has("aria-activedescendant")).toBe(false);
  });

  test("关闭回收：controls/activedescendant 移除，expanded 回 false", () => {
    const { el, attrs } = fakeEl();
    setMenuA11y(el, "lb", menuOptionId("lb", 1));
    releaseMenuA11y(el, "lb");
    expect(attrs.has("aria-controls")).toBe(false);
    expect(attrs.has("aria-activedescendant")).toBe(false);
    expect(attrs.get("aria-expanded")).toBe("false");
  });

  test("先后挂载：过期菜单迟到的回收不清掉后挂菜单刚写好的属性", () => {
    const { el, attrs } = fakeEl();
    setMenuA11y(el, "file", menuOptionId("file", 2));
    releaseMenuA11y(el, "slash");
    expect(attrs.get("aria-controls")).toBe("file");
    expect(attrs.get("aria-expanded")).toBe("true");
    expect(attrs.get("aria-activedescendant")).toBe("file-opt-2");
  });
});
