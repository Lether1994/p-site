package server

import (
	"encoding/json"
	stdhtml "html"
	"net/http"
	"strings"
	"unicode/utf8"
)

func htmlUnescape(s string) string { return stdhtml.UnescapeString(s) }

func (s *Server) handleGetAIConfig(w http.ResponseWriter, _ *http.Request) {
	if s.ai == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	st := s.ai.status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "enabled": st.Enabled, "baseUrl": st.BaseURL, "model": st.Model,
		"systemPrompt": st.SystemPrompt, "maxTokens": st.MaxTokens,
		"hasKey": st.HasKey, "keyHint": st.KeyHint, "defaultPrompt": st.DefaultPrompt,
	})
}

func (s *Server) handleUpdateAIConfig(w http.ResponseWriter, r *http.Request) {
	if s.ai == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 32<<10)
	var req aiConfigUpdate
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	if err := s.ai.update(req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": err.Error()})
		return
	}
	st := s.ai.status()
	writeJSON(w, http.StatusOK, map[string]any{
		"ok": true, "enabled": st.Enabled, "baseUrl": st.BaseURL, "model": st.Model,
		"systemPrompt": st.SystemPrompt, "maxTokens": st.MaxTokens,
		"hasKey": st.HasKey, "keyHint": st.KeyHint, "defaultPrompt": st.DefaultPrompt,
	})
}

func (s *Server) handleTestAIConfig(w http.ResponseWriter, r *http.Request) {
	if s.ai == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	if !s.ai.status().Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请先保存并启用 AI 助手"})
		return
	}
	ctx := r.Context()
	reply, up, latency, err := s.ai.complete(ctx, "你是连接测试助手。", "请只回复两个字母：OK")
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "latencyMs": latency})
		return
	}
	preview, _ := truncateRunes(reply, 200)
	resp := map[string]any{"ok": true, "reply": preview, "latencyMs": latency, "model": s.ai.status().Model}
	if up != nil {
		resp["usage"] = map[string]int{
			"promptTokens": up.Usage.PromptTokens, "completionTokens": up.Usage.CompletionTokens,
			"totalTokens": up.Usage.TotalTokens,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}

type aiChatRequest struct {
	Message   string `json:"message"`
	ResumeID  string `json:"resumeId"`
	Selection string `json:"selection"`
}

// handleAIChat is the resume editor assistant endpoint. It builds a bounded
// context (current HTML resume plain text + selected text) and relays a single
// chat turn to the configured API. It never modifies the resume itself.
func (s *Server) handleAIChat(w http.ResponseWriter, r *http.Request) {
	if s.ai == nil {
		writeJSON(w, http.StatusInternalServerError, map[string]any{"ok": false, "error": "数据目录未配置"})
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, 64<<10)
	var req aiChatRequest
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请求格式不正确"})
		return
	}
	msg := strings.TrimSpace(req.Message)
	if msg == "" {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "请输入要问 AI 的内容"})
		return
	}
	if utf8.RuneCountInString(msg) > 4000 {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "单条消息不超过 4000 字"})
		return
	}
	selection := strings.TrimSpace(req.Selection)
	if utf8.RuneCountInString(selection) > 6000 {
		selection, _ = truncateRunes(selection, 6000)
	}
	cfgStatus := s.ai.status()
	if !cfgStatus.Enabled {
		writeJSON(w, http.StatusBadRequest, map[string]any{"ok": false, "error": "AI 助手未启用，请先在「AI 设置」中配置并启用"})
		return
	}
	system := cfgStatus.SystemPrompt
	if strings.TrimSpace(system) == "" {
		system = defaultAISystemPrompt
	}
	// Optional resume context (HTML resumes only; never expose other resumes).
	if rid := strings.TrimSpace(req.ResumeID); rid != "" && s.resumes != nil {
		if res, ok := s.resumes.get(rid); ok {
			if res.Type == "html" {
				if data, err := s.resumes.content(res); err == nil {
					text := htmlToPlainText(string(data))
					text, cut := truncateRunes(text, 12000)
					if text != "" {
						system += "\n\n----- 当前简历文本（供你参考）-----\n" + text
						if cut {
							system += "\n（简历文本过长，后文已截断）"
						}
					}
				}
			} else {
				system += "\n\n（当前展示的简历是 " + strings.ToUpper(res.Type) + " 文件，无法直接读取文本；请让用户在对话里粘贴相关段落。）"
			}
		}
	}
	if selection != "" {
		system += "\n\n----- 用户在编辑器里选中的文字 -----\n" + selection
	}
	reply, up, latency, err := s.ai.complete(r.Context(), system, msg)
	if err != nil {
		writeJSON(w, http.StatusBadGateway, map[string]any{"ok": false, "error": err.Error(), "latencyMs": latency})
		return
	}
	resp := map[string]any{"ok": true, "reply": reply, "latencyMs": latency, "model": cfgStatus.Model}
	if up != nil {
		resp["usage"] = map[string]int{
			"promptTokens": up.Usage.PromptTokens, "completionTokens": up.Usage.CompletionTokens,
			"totalTokens": up.Usage.TotalTokens,
		}
	}
	writeJSON(w, http.StatusOK, resp)
}
