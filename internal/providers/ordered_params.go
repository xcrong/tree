package providers

import (
	"bytes"
	"encoding/json"
	"sort"
)

// orderedToolParams 把工具参数 schema 序列化为保序 JSON：Go map 默认按字母序输出，
// description 会排到 cmd/code/path 之后；模型逐字生成参数时先写 description 的
// 反思效果靠字段顺序，故 properties 里 description 恒排第一、required 里亦然。
// 其余键保持字母序（与 encoding/json 口径一致，prompt 缓存不因顺序漂移失效）。
// 解析失败/非 map 形态回退普通 Marshal，不让顺序优化挡住请求。
func orderedToolParams(params map[string]any) json.RawMessage {
	if params == nil {
		params = map[string]any{"type": "object", "properties": map[string]any{}}
	}
	var buf bytes.Buffer
	if err := writeOrderedValue(&buf, params, false); err != nil {
		b, _ := json.Marshal(params)
		return b
	}
	return buf.Bytes()
}

// writeOrderedValue 递归写 JSON：inProperties 表示当前 map 是 schema 的 properties，
// 其中 description 键排第一；required 数组同样把 description 提前。
func writeOrderedValue(buf *bytes.Buffer, v any, inProperties bool) error {
	switch val := v.(type) {
	case map[string]any:
		keys := make([]string, 0, len(val))
		for k := range val {
			keys = append(keys, k)
		}
		sort.Strings(keys)
		if inProperties {
			for i, k := range keys {
				if k == "description" && i > 0 {
					copy(keys[1:i+1], keys[:i])
					keys[0] = k
					break
				}
			}
		}
		buf.WriteByte('{')
		for i, k := range keys {
			if i > 0 {
				buf.WriteByte(',')
			}
			kb, err := json.Marshal(k)
			if err != nil {
				return err
			}
			buf.Write(kb)
			buf.WriteByte(':')
			if k == "required" {
				if err := writeOrderedRequired(buf, val[k]); err != nil {
					return err
				}
				continue
			}
			if err := writeOrderedValue(buf, val[k], k == "properties"); err != nil {
				return err
			}
		}
		buf.WriteByte('}')
		return nil
	case []any:
		buf.WriteByte('[')
		for i, item := range val {
			if i > 0 {
				buf.WriteByte(',')
			}
			if err := writeOrderedValue(buf, item, false); err != nil {
				return err
			}
		}
		buf.WriteByte(']')
		return nil
	default:
		b, err := json.Marshal(v)
		if err != nil {
			return err
		}
		buf.Write(b)
		return nil
	}
}

// writeOrderedRequired 写 required 数组：description 提前到首位，其余保原序。
func writeOrderedRequired(buf *bytes.Buffer, v any) error {
	var items []any
	switch req := v.(type) {
	case []string:
		for _, r := range req {
			items = append(items, r)
		}
	case []any:
		items = append(items, req...)
	default:
		return writeOrderedValue(buf, v, false)
	}
	for i, item := range items {
		if item == "description" && i > 0 {
			copy(items[1:i+1], items[:i])
			items[0] = item
			break
		}
	}
	buf.WriteByte('[')
	for i, item := range items {
		if i > 0 {
			buf.WriteByte(',')
		}
		if err := writeOrderedValue(buf, item, false); err != nil {
			return err
		}
	}
	buf.WriteByte(']')
	return nil
}
