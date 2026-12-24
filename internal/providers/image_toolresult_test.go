package providers

import "testing"

// toolresult 带图时的三协议分支（pi 口径）；无图时保持原字符串形态。
func toolImageReq(withImage bool) ChatReq {
	req := ChatReq{Model: "m", Messages: []Message{
		{Role: "assistant", Blocks: []Block{{Kind: "toolcall", ToolID: "c1", Name: "read", Args: `{"path":"a.png"}`}}},
		{Role: "tool", Blocks: []Block{{Kind: "toolresult", ToolID: "c1", Text: "Read image file a.png [image/png]."}}},
	}}
	if withImage {
		req.ToolImages = map[string][]string{"c1": {testImageDataURL}}
	}
	return req
}

func TestToolResultImageBranches(t *testing.T) {
	// Anthropic：tool_result.content = text + image(base64 source)。
	_, msgs := toAnthropicMessages(toolImageReq(true))
	if len(msgs) != 2 {
		t.Fatalf("Anthropic 消息数应为 2（assistant + 伪装 user），实际 %d", len(msgs))
	}
	m, _ := msgs[1].(map[string]any)
	content, _ := m["content"].([]any)
	if len(content) != 1 {
		t.Fatalf("应 1 个 tool_result 块，实际 %+v", content)
	}
	tr, _ := content[0].(map[string]any)
	parts, _ := tr["content"].([]any)
	if len(parts) != 2 {
		t.Fatalf("tool_result.content 应为 text+image 数组，实际 %+v", parts)
	}
	txt, _ := parts[0].(map[string]any)
	img, _ := parts[1].(map[string]any)
	if txt["type"] != "text" || txt["text"] != "Read image file a.png [image/png]." || img["type"] != "image" {
		t.Fatalf("Anthropic 块内容错误: %+v", parts)
	}
	src, _ := img["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != "iVBORw0KGgo=" {
		t.Fatalf("Anthropic base64 source 错误: %+v", src)
	}
	_, plain := toAnthropicMessages(toolImageReq(false))
	pm, _ := plain[1].(map[string]any)
	pcontent, _ := pm["content"].([]any)
	pitem, _ := pcontent[0].(map[string]any)
	if s, ok := pitem["content"].(string); !ok || s == "" {
		t.Fatalf("无图时 content 应保持字符串，实际 %T", pitem["content"])
	}

	// Responses：function_call_output.output = input_text + input_image。
	input := toResponsesInput(toolImageReq(true))
	if len(input) != 2 {
		t.Fatalf("Responses input 数应为 2（function_call + output），实际 %d", len(input))
	}
	item, _ := input[1].(map[string]any)
	out, _ := item["output"].([]any)
	if len(out) != 2 {
		t.Fatalf("output 应为 input_text+input_image，实际 %+v", out)
	}
	t1, _ := out[0].(map[string]any)
	i1, _ := out[1].(map[string]any)
	if t1["type"] != "input_text" || i1["type"] != "input_image" || i1["image_url"] != testImageDataURL {
		t.Fatalf("Responses 块内容错误: %+v", out)
	}

	// Chat：tool 消息只发文本，图另起 user 消息。
	chat := toChatRequest("m", toolImageReq(true))
	if len(chat.Messages) != 3 {
		t.Fatalf("Chat 应 assistant+tool+user 三条消息，实际 %d: %+v", len(chat.Messages), chat.Messages)
	}
	if chat.Messages[1].Role != "tool" || chat.Messages[1].Content != "Read image file a.png [image/png]." {
		t.Fatalf("tool 消息应只带文本，实际 %+v", chat.Messages[1])
	}
	ordered, ok := chat.Messages[2].Content.([]any)
	if !ok || len(ordered) != 2 {
		t.Fatalf("附图的 user 消息应 text+image_url，实际 %+v", chat.Messages[2].Content)
	}
	lead, _ := ordered[0].(map[string]any)
	ci, _ := ordered[1].(map[string]any)
	url, _ := ci["image_url"].(map[string]any)
	if lead["text"] != "Attached image(s) from tool result:" || ci["type"] != "image_url" || url["url"] != testImageDataURL {
		t.Fatalf("Chat 附图消息错误: %+v", ordered)
	}
	// 纯图 toolresult 用占位文本。
	pure := toolImageReq(true)
	pure.Messages[1].Blocks[0].Text = ""
	pureChat := toChatRequest("m", pure)
	if pureChat.Messages[1].Content != "(see attached image)" {
		t.Fatalf("纯图 tool 消息应占位，实际 %+v", pureChat.Messages[1])
	}
}
