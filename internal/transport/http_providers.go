package transport

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
)

// listProviders 返回 provider 列表（id/model + 当前值标 Current）。
// 未接 SetProviders 时 501：main 必须组装，单测裸 Server 允许缺省。
func (s *Server) listProviders(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	out := s.provs.ListProviders()
	if out == nil {
		out = []ProviderInfo{}
	}
	writeJSON(w, http.StatusOK, out)
}

// switchProvider 切底栏当前 provider+模型（不断事件泵）：{id, model?}（model 为空守该供应商当前值）。
// 同时把选择写回 [defaults].provider/model 落盘，重启由配置还原；主会话只走显式>快照。
// 未知 id →404，模型不在档案/构建失败 →400/500；在跑 turn 保持旧实现。
func (s *Server) switchProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	var req struct {
		ID    string `json:"id"`
		Model string `json:"model"`
	}
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("id 为空"))
		return
	}
	info, err := s.provs.SwitchProvider(strings.TrimSpace(req.ID), strings.TrimSpace(req.Model))
	if err != nil {
		switch {
		case errors.Is(err, ErrUnknownProvider),
			strings.Contains(err.Error(), "未知供应商"):
			writeErr(w, r, http.StatusNotFound, err)
		case errors.Is(err, ErrModelNotInProfiles),
			strings.Contains(err.Error(), "不在供应商"):
			writeErr(w, r, http.StatusBadRequest, err)
		default:
			writeErr(w, r, http.StatusInternalServerError, err)
		}
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// ---------- providers CRUD + models + defaults ----------

// createProvider 新建供应商：POST /api/providers（201，重复 ID 409，校验问题 400）。
func (s *Server) createProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	var req ProviderWrite
	if !decodeBody(w, r, &req) {
		return
	}
	if strings.TrimSpace(req.ID) == "" {
		writeErr(w, r, http.StatusBadRequest, fmt.Errorf("id 为空"))
		return
	}
	info, err := s.provs.CreateProvider(req)
	if err != nil {
		if strings.Contains(err.Error(), "构建供应商") {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusCreated, info)
}

// updateProvider 更新供应商：PUT /api/providers/{id}（不存在 404，校验 400）。
// 三 Key 全空=保持原样（由 ProviderStore 实现）。
func (s *Server) updateProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	id := r.PathValue("id")
	var req ProviderWrite
	if !decodeBody(w, r, &req) {
		return
	}
	info, err := s.provs.UpdateProvider(id, req)
	if err != nil {
		if strings.Contains(err.Error(), "构建供应商") {
			writeErr(w, r, http.StatusInternalServerError, err)
			return
		}
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, info)
}

// deleteProvider 删除供应商：DELETE /api/providers/{id}。
// 不存在 404；删 current 或删至空 409。
func (s *Server) deleteProvider(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	id := r.PathValue("id")
	if err := s.provs.DeleteProvider(id); err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{})
}

// providerModels 拉模型列表：GET /api/providers/{id}/models。
// 不存在 404；上游成功 {models,source:"upstream"}，失败 {models:已配置列表，
// source:"configured",error} 且 200（由 ProviderStore 兜底）。
func (s *Server) providerModels(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	id := r.PathValue("id")
	res, err := s.provs.FetchProviderModels(id)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	if res.Models == nil {
		res.Models = []string{}
	}
	writeJSON(w, http.StatusOK, res)
}

// getDefaults 读默认绑定：GET /api/config/defaults。
func (s *Server) getDefaults(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	writeJSON(w, http.StatusOK, s.provs.GetDefaults())
}

// setDefaults 写默认绑定：PUT /api/config/defaults（校验问题 400）。
func (s *Server) setDefaults(w http.ResponseWriter, r *http.Request) {
	if s.provs == nil {
		writeErr(w, r, http.StatusNotImplemented, fmt.Errorf("providers 未启用"))
		return
	}
	var req DefaultsInfo
	if !decodeBody(w, r, &req) {
		return
	}
	out, err := s.provs.SetDefaults(req)
	if err != nil {
		writeErr(w, r, statusFor(err), err)
		return
	}
	writeJSON(w, http.StatusOK, out)
}
