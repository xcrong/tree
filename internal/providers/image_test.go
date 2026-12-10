package providers

import "testing"

const testImageDataURL = "data:image/png;base64,iVBORw0KGgo="

func imageUserReq(extra ...Block) ChatReq {
	blocks := []Block{
		{Kind: "text", Text: "看这张图"},
		{Kind: "image", Name: "att_x", Args: testImageDataURL},
		{Kind: "image", Name: "att_empty"}, // 空图跳过
	}
	blocks = append(blocks, extra...)
	return ChatReq{Model: "m", Messages: []Message{{Role: "user", Blocks: blocks}}}
}

// TestImageBranchChat：dataURL 进→chat 数组形态（text+image_url），空图跳过，纯文本仍走字符串。
func TestImageBranchChat(t *testing.T) {
	out := toChatRequest("m", imageUserReq())
	if len(out.Messages) != 1 {
		t.Fatalf("消息数错误: %+v", out.Messages)
	}
	content, ok := out.Messages[0].Content.([]any)
	if !ok {
		t.Fatalf("有图时 Content 应为数组，实际 %T", out.Messages[0].Content)
	}
	if len(content) != 2 {
		t.Fatalf("应为 text+image 两块，实际 %+v", content)
	}
	txt, _ := content[0].(map[string]any)
	if txt["type"] != "text" || txt["text"] != "看这张图" {
		t.Fatalf("文本块错误: %+v", content[0])
	}
	img, _ := content[1].(map[string]any)
	if img["type"] != "image_url" {
		t.Fatalf("图片块类型错误: %+v", content[1])
	}
	src, _ := img["image_url"].(map[string]any)
	if src["url"] != testImageDataURL {
		t.Fatalf("dataURL 透传错误: %+v", img["image_url"])
	}
	// 纯文本兼容：无图仍走字符串。
	plain := toChatRequest("m", baseReq())
	if s, ok := plain.Messages[0].Content.(string); !ok || s != "列一下目录" {
		t.Fatalf("无图时 Content 应保持字符串，实际 %T %v", plain.Messages[0].Content, plain.Messages[0].Content)
	}
}

// TestImageBranchResponses：dataURL 进→input_image 块，空图跳过。
func TestImageBranchResponses(t *testing.T) {
	input := toResponsesInput(imageUserReq())
	if len(input) != 1 {
		t.Fatalf("条数错误: %+v", input)
	}
	item, _ := input[0].(map[string]any)
	content, _ := item["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("应为 input_text+input_image 两块，实际 %+v", content)
	}
	txt, _ := content[0].(map[string]any)
	if txt["type"] != "input_text" || txt["text"] != "看这张图" {
		t.Fatalf("文本块错误: %+v", content[0])
	}
	img, _ := content[1].(map[string]any)
	if img["type"] != "input_image" || img["image_url"] != testImageDataURL {
		t.Fatalf("图片块错误: %+v", content[1])
	}
}

// TestImageBranchAnthropic：dataURL 进→base64 source（mime+b64 拆回），非法格式跳过。
func TestImageBranchAnthropic(t *testing.T) {
	_, msgs := toAnthropicMessages(imageUserReq(Block{Kind: "image", Name: "att_bad", Args: "not-a-data-url"}))
	if len(msgs) != 1 {
		t.Fatalf("条数错误: %+v", msgs)
	}
	m, _ := msgs[0].(map[string]any)
	content, _ := m["content"].([]any)
	if len(content) != 2 {
		t.Fatalf("应为 text+image 两块（空图/坏图跳过），实际 %+v", content)
	}
	img, _ := content[1].(map[string]any)
	if img["type"] != "image" {
		t.Fatalf("图片块类型错误: %+v", content[1])
	}
	src, _ := img["source"].(map[string]any)
	if src["type"] != "base64" || src["media_type"] != "image/png" || src["data"] != "iVBORw0KGgo=" {
		t.Fatalf("base64 source 错误: %+v", img["source"])
	}
}

// TestImageOrderInterleaved：交错序 [text A, image, text B] 按块原序三段发射。
func TestImageOrderInterleaved(t *testing.T) {
	req := ChatReq{Model: "m", Messages: []Message{{Role: "user", Blocks: []Block{
		{Kind: "text", Text: "A"},
		{Kind: "image", Name: "att_d", Args: testImageDataURL},
		{Kind: "text", Text: "B"},
	}}}}

	// chat: [text A, image_url, text B]
	chatOut := toChatRequest("m", req)
	chatContent, ok := chatOut.Messages[0].Content.([]any)
	if !ok || len(chatContent) != 3 {
		t.Fatalf("chat 交错应为三段，实际 %T %+v", chatOut.Messages[0].Content, chatOut.Messages[0].Content)
	}
	if c0, _ := chatContent[0].(map[string]any); c0["type"] != "text" || c0["text"] != "A" {
		t.Fatalf("chat 第一段错误: %+v", chatContent[0])
	}
	if c1, _ := chatContent[1].(map[string]any); c1["type"] != "image_url" {
		t.Fatalf("chat 第二段错误: %+v", chatContent[1])
	} else if src, _ := c1["image_url"].(map[string]any); src["url"] != testImageDataURL {
		t.Fatalf("chat dataURL 透传错误: %+v", c1["image_url"])
	}
	if c2, _ := chatContent[2].(map[string]any); c2["type"] != "text" || c2["text"] != "B" {
		t.Fatalf("chat 第三段错误: %+v", chatContent[2])
	}

	// responses: [input_text A, input_image, input_text B]
	respInput := toResponsesInput(req)
	respItem, _ := respInput[0].(map[string]any)
	respContent, _ := respItem["content"].([]any)
	if len(respContent) != 3 {
		t.Fatalf("responses 交错应为三段，实际 %+v", respContent)
	}
	if r0, _ := respContent[0].(map[string]any); r0["type"] != "input_text" || r0["text"] != "A" {
		t.Fatalf("responses 第一段错误: %+v", respContent[0])
	}
	if r1, _ := respContent[1].(map[string]any); r1["type"] != "input_image" || r1["image_url"] != testImageDataURL {
		t.Fatalf("responses 第二段错误: %+v", respContent[1])
	}
	if r2, _ := respContent[2].(map[string]any); r2["type"] != "input_text" || r2["text"] != "B" {
		t.Fatalf("responses 第三段错误: %+v", respContent[2])
	}

	// anthropic: [text A, image, text B]（已按序，加断言即可）
	_, msgs := toAnthropicMessages(req)
	am, _ := msgs[0].(map[string]any)
	acontent, _ := am["content"].([]any)
	if len(acontent) != 3 {
		t.Fatalf("anthropic 交错应为三段，实际 %+v", acontent)
	}
	if a0, _ := acontent[0].(map[string]any); a0["type"] != "text" || a0["text"] != "A" {
		t.Fatalf("anthropic 第一段错误: %+v", acontent[0])
	}
	if a1, _ := acontent[1].(map[string]any); a1["type"] != "image" {
		t.Fatalf("anthropic 第二段错误: %+v", acontent[1])
	}
	if a2, _ := acontent[2].(map[string]any); a2["type"] != "text" || a2["text"] != "B" {
		t.Fatalf("anthropic 第三段错误: %+v", acontent[2])
	}
}
