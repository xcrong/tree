package providers

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/xcrong/tree/internal/logging"
	"github.com/xcrong/tree/internal/version"
)

// modelsURL 拼模型列表端点：镜像三协议 endpoint 后缀口径——先剥掉可能已带在
// base 上的 /chat/completions|/responses|/messages|/v1/models|/models 后缀，
// 再拼 /models（base 以 /v1 结尾时）或 /v1/models，避免路径重复。
func modelsURL(base string) string {
	base = strings.TrimRight(base, "/")
	for _, suf := range []string{"/chat/completions", "/responses", "/messages", "/v1/models", "/models"} {
		if strings.HasSuffix(base, suf) {
			base = strings.TrimSuffix(base, suf)
			break
		}
	}
	if strings.HasSuffix(base, "/v1") {
		return base + "/models"
	}
	return base + "/v1/models"
}

// FetchModels 按 Kind 向供应商拉模型列表（10s 超时，带该供应商真 Key）。
// 解析兼容 {"data":[{"id":...}]} 与 {"models":[...]}（元素可为对象或纯字符串），去重保序。
// 非 200/解析失败返回带状态码与截断 body 的 error（不记 Key/完整头）。
func FetchModels(cp CustomProvider) ([]string, error) {
	key, plain, err := cp.ResolveKey()
	if err != nil {
		return nil, err
	}
	if plain {
		slog.Warn("供应商使用明文 api_key", "id", cp.ID, "hint", "建议改用 api_key_env 或 api_key_file")
	}
	base := strings.TrimRight(cp.BaseURL, "/")
	url := modelsURL(base)
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, fmt.Errorf("建模型请求失败: %w", err)
	}
	req.Header.Set("Accept", "application/json")
	req.Header.Set("User-Agent", version.UserAgent())
	switch cp.Kind {
	case KindAnthropic:
		if key != "" {
			req.Header.Set("x-api-key", key)
		}
		req.Header.Set("anthropic-version", "2023-06-01")
	default: // chat|responses
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
	}
	client := &http.Client{Timeout: 10 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("拉模型列表失败（状态未知 %s）：%w", url, err)
	}
	defer resp.Body.Close()
	raw, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	bodyStr := strings.TrimSpace(string(raw))
	if resp.StatusCode != 200 {
		return nil, fmt.Errorf("provider %s 返回 %d：%s", url, resp.StatusCode, logging.Trunc(bodyStr, 500))
	}
	models, perr := parseModelsList(raw)
	if perr != nil {
		return nil, fmt.Errorf("解析模型列表失败（状态 %d %s）：%s", resp.StatusCode, logging.Trunc(bodyStr, 500), perr)
	}
	return models, nil
}

func parseModelsList(raw []byte) ([]string, error) {
	var top map[string]json.RawMessage
	if err := json.Unmarshal(raw, &top); err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	var out []string
	found := false
	for _, key := range []string{"data", "models"} {
		rawList, ok := top[key]
		if !ok {
			continue
		}
		found = true
		var elems []json.RawMessage
		if err := json.Unmarshal(rawList, &elems); err != nil {
			return nil, fmt.Errorf("%s 非数组: %w", key, err)
		}
		for _, el := range elems {
			var id string
			var obj struct {
				ID string `json:"id"`
			}
			if err := json.Unmarshal(el, &obj); err == nil && obj.ID != "" {
				id = obj.ID
			} else if err := json.Unmarshal(el, &id); err != nil {
				continue
			}
			if strings.TrimSpace(id) == "" || seen[id] {
				continue
			}
			seen[id] = true
			out = append(out, id)
		}
	}
	if !found {
		return nil, fmt.Errorf("响应缺 data/models 列表")
	}
	if out == nil {
		out = []string{}
	}
	return out, nil
}
