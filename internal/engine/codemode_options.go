package engine

import (
	"fmt"

	"github.com/xcrong/tree/internal/prompt"
)

// codemodeOptions 是 [codemode] TOML 段的运行时投影。
type codemodeOptions struct {
	Mode         string
	InlineBudget int
}

// SetCodemodeOptions 更新 codemode 呈现选项：mode 只接受 on|only，
// inlineBudget < 0 归零。非法 mode 返回错误，配置面见 providers.ValidateCodemode。
func (e *Engine) SetCodemodeOptions(mode string, inlineBudget int) error {
	if mode == "" {
		mode = prompt.CodemodeModeOn
	}
	if mode != prompt.CodemodeModeOn && mode != prompt.CodemodeModeOnly {
		return fmt.Errorf("codemode.mode 非法 %q，应为 on|only", mode)
	}
	if inlineBudget < 0 {
		inlineBudget = 0
	}
	e.codemodeOpts.Store(codemodeOptions{Mode: mode, InlineBudget: inlineBudget})
	return nil
}

func (e *Engine) getCodemodeOptions() codemodeOptions {
	if v := e.codemodeOpts.Load(); v != nil {
		if o, ok := v.(codemodeOptions); ok {
			return o
		}
	}
	return codemodeOptions{Mode: prompt.CodemodeModeOn}
}
