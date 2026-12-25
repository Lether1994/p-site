package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"
	"unicode/utf8"
)

const defaultAISystemPrompt = `你是求职简历编辑助手。请遵守：
1. 只基于用户提供的简历内容和事实提出修改建议，绝不编造工作经历、公司、项目、数字或证书。
2. 优先给出可执行、简洁的建议（例如具体替换成哪句话、删哪些冗余、如何量化成果）。
3. 修改建议尽量保持一页 A4 的篇幅；如果内容超页，指出精简优先顺序。
4. 回答使用中文（除非用户要求其他语言），不要输出与任务无关的内容。`

// AIConfig is the admin-managed "AI 设置" (any OpenAI-compatible chat API or
// self-hosted agent gateway). Stored in data/ai-config.json with 0600.
type AIConfig struct {
	Enabled      bool   `json:"enabled"`
	BaseURL      string `json:"baseUrl,omitempty"`
	APIKey       string `json:"apiKey,omitempty"`
	Model        string `json:"model,omitempty"`
	SystemPrompt string `json:"systemPrompt,omitempty"`
	MaxTokens    int    `json:"maxTokens,omitempty"`
}

type aiStore struct {
	mu   sync.Mutex
	path string
	cfg  AIConfig
}

func newAIStore(dataDir string) *aiStore {
	s := &aiStore{path: filepath.Join(dataDir, "ai-config.json")}
	b, err := os.ReadFile(s.path)
	if err == nil {
		_ = json.Unmarshal(b, &s.cfg)
		return s
	}
	// Optional environment fallback (only when no config file exists yet).
	s.cfg = AIConfig{
		Enabled:      envBool("AI_ENABLED"),
		BaseURL:      strings.TrimSpace(os.Getenv("AI_BASE_URL")),
		APIKey:       strings.TrimSpace(os.Getenv("AI_API_KEY")),
		Model:        strings.TrimSpace(os.Getenv("AI_MODEL")),
		SystemPrompt: os.Getenv("AI_SYSTEM_PROMPT"),
	}
	if n, err := strconv.Atoi(strings.TrimSpace(os.Getenv("AI_MAX_TOKENS"))); err == nil {
		s.cfg.MaxTokens = n
	}
	return s
}

func envBool(k string) bool {
	v := strings.ToLower(strings.TrimSpace(os.Getenv(k)))
	return v == "1" || v == "true" || v == "yes" || v == "on"
}

func (s *aiStore) persistLocked() error {
	b, err := json.MarshalIndent(s.cfg, "", "  ")
	if err != nil {
		return err
	}
	b = append(b, '\n')
	return writeFileAtomic(s.path, b, 0o600)
}

type aiStatus struct {
	Enabled        bool   `json:"enabled"`
	BaseURL        string `json:"baseUrl,omitempty"`
	Model          string `json:"model,omitempty"`
	SystemPrompt   string `json:"systemPrompt,omitempty"`
	MaxTokens      int    `json:"maxTokens"`
	HasKey         bool   `json:"hasKey"`
	KeyHint        string `json:"keyHint,omitempty"`
	DefaultPrompt  string `json:"defaultPrompt"`
	ConfigFilePath string `json:"configFilePath,omitempty"`
}

func (s *aiStore) status() aiStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	c := s.cfg
	out := aiStatus{
		Enabled: c.Enabled, BaseURL: c.BaseURL, Model: c.Model, SystemPrompt: c.SystemPrompt,
		MaxTokens: c.MaxTokens, HasKey: c.APIKey != "", DefaultPrompt: defaultAISystemPrompt,
	}
	if c.APIKey != "" {
		if len(c.APIKey) >= 8 {
			out.KeyHint = "••••" + c.APIKey[len(c.APIKey)-4:]
		} else {
			out.KeyHint = "••••"
		}
	}
	return out
}

type aiConfigUpdate struct {
	Enabled      bool   `json:"enabled"`
	BaseURL      string `json:"baseUrl"`
	APIKey       string `json:"apiKey"` // empty = keep existing
	Model        string `json:"model"`
	SystemPrompt string `json:"systemPrompt"`
	MaxTokens    int    `json:"maxTokens"`
	ClearKey     bool   `json:"clearKey"`
}

func validateAIBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", nil
	}
	if len(raw) > 300 {
		return "", errors.New("接口地址不能超过 300 字符")
	}
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return "", errors.New("接口地址需为 http(s):// 开头的完整地址")
	}
	return strings.TrimRight(raw, "/"), nil
}

func (s *aiStore) update(req aiConfigUpdate) error {
	base, err := validateAIBaseURL(req.BaseURL)
	if err != nil {
		return err
	}
	model := strings.TrimSpace(req.Model)
	if utf8.RuneCountInString(model) > 100 {
		return errors.New("模型名不能超过 100 字")
	}
	key := strings.TrimSpace(req.APIKey)
	if len(key) > 400 {
		return errors.New("API Key 过长")
	}
	sys := strings.TrimSpace(req.SystemPrompt)
	if utf8.RuneCountInString(sys) > 8000 {
		return errors.New("系统提示词不能超过 8000 字")
	}
	// Saving the default prompt text keeps "use default" semantics so future
	// default updates still apply.
	if sys == strings.TrimSpace(defaultAISystemPrompt) {
		sys = ""
	}
	maxTok := req.MaxTokens
	if maxTok == 0 {
		maxTok = 800
	}
	if maxTok < 64 || maxTok > 8192 {
		return errors.New("最大输出 tokens 需在 64–8192 之间")
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if req.ClearKey {
		s.cfg.APIKey = ""
	} else if key != "" {
		s.cfg.APIKey = key
	}
	s.cfg.Enabled = req.Enabled
	s.cfg.BaseURL = base
	s.cfg.Model = model
	s.cfg.SystemPrompt = sys
	s.cfg.MaxTokens = maxTok
	if s.cfg.Enabled {
		if s.cfg.BaseURL == "" {
			return errors.New("启用 AI 助手前请填写接口地址")
		}
		if s.cfg.Model == "" {
			return errors.New("启用 AI 助手前请填写模型名")
		}
		if s.cfg.APIKey == "" {
			return errors.New("启用 AI 助手前请填写 API Key")
		}
	}
	return s.persistLocked()
}

// ---------- upstream OpenAI-compatible client ----------

var reVersionSeg = regexp.MustCompile(`/v\d+(?:beta\d*)?$`)

func aiChatEndpoint(base string) string {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if strings.HasSuffix(base, "/chat/completions") {
		return base
	}
	if u, err := url.Parse(base); err == nil && reVersionSeg.MatchString(u.Path) {
		return base + "/chat/completions"
	}
	return base + "/v1/chat/completions"
}

type aiChatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type aiUpstreamReq struct {
	Model       string          `json:"model"`
	Messages    []aiChatMessage `json:"messages"`
	Temperature float64         `json:"temperature,omitempty"`
	MaxTokens   int             `json:"max_tokens,omitempty"`
	Stream      bool            `json:"stream"`
}

type aiUpstreamResp struct {
	Choices []struct {
		Message struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		} `json:"message"`
		FinishReason string `json:"finish_reason"`
	} `json:"choices"`
	Usage struct {
		PromptTokens     int `json:"prompt_tokens"`
		CompletionTokens int `json:"completion_tokens"`
		TotalTokens      int `json:"total_tokens"`
	} `json:"usage"`
	Error *struct {
		Message string `json:"message"`
		Type    string `json:"type"`
	} `json:"error,omitempty"`
}

// complete calls the configured OpenAI-compatible endpoint server-side so the
// API key never reaches the browser.
func (s *aiStore) complete(ctx context.Context, system, user string) (string, *aiUpstreamResp, int64, error) {
	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	if !cfg.Enabled {
		return "", nil, 0, errors.New("AI 助手未启用（AI 设置）")
	}
	if cfg.BaseURL == "" || strings.TrimSpace(cfg.APIKey) == "" || cfg.Model == "" {
		return "", nil, 0, errors.New("AI 助手配置不完整，请先在「AI 设置」中填写接口地址、API Key 和模型")
	}
	maxTok := cfg.MaxTokens
	if maxTok <= 0 {
		maxTok = 800
	}
	payload := aiUpstreamReq{
		Model: cfg.Model,
		Messages: []aiChatMessage{
			{Role: "system", Content: system},
			{Role: "user", Content: user},
		},
		Temperature: 0.3,
		MaxTokens:   maxTok,
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return "", nil, 0, err
	}
	httpReq, err := http.NewRequestWithContext(ctx, http.MethodPost, aiChatEndpoint(cfg.BaseURL), bytes.NewReader(body))
	if err != nil {
		return "", nil, 0, errors.New("接口地址无效：" + err.Error())
	}
	httpReq.Header.Set("Content-Type", "application/json")
	httpReq.Header.Set("Authorization", "Bearer "+cfg.APIKey)
	client := &http.Client{Timeout: 90 * time.Second}
	start := time.Now()
	resp, err := client.Do(httpReq)
	latency := time.Since(start).Milliseconds()
	if err != nil {
		return "", nil, latency, errors.New("连接 AI 接口失败：" + err.Error())
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	if err != nil {
		return "", nil, latency, errors.New("读取 AI 响应失败：" + err.Error())
	}
	var out aiUpstreamResp
	_ = json.Unmarshal(raw, &out)
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		msg := ""
		if out.Error != nil && out.Error.Message != "" {
			msg = out.Error.Message
		}
		if msg == "" {
			msg = strings.TrimSpace(string(raw))
			if len(msg) > 300 {
				msg = msg[:300] + "…"
			}
		}
		return "", &out, latency, fmt.Errorf("AI 接口返回 HTTP %d：%s", resp.StatusCode, msg)
	}
	if len(out.Choices) == 0 {
		if out.Error != nil && out.Error.Message != "" {
			return "", &out, latency, errors.New(out.Error.Message)
		}
		return "", &out, latency, errors.New("AI 接口返回了空结果（请检查模型名是否正确）")
	}
	reply := strings.TrimSpace(out.Choices[0].Message.Content)
	if reply == "" {
		return "", &out, latency, errors.New("AI 返回内容为空")
	}
	return reply, &out, latency, nil
}

var reScriptStyle = regexp.MustCompile(`(?is)<(script|style)[^>]*>.*?</(script|style)>|<[^>]+>`)

func htmlToPlainText(s string) string {
	s = reScriptStyle.ReplaceAllString(s, " ")
	s = htmlUnescape(s)
	lines := strings.Split(s, "\n")
	out := make([]string, 0, len(lines))
	for _, ln := range lines {
		ln = strings.Join(strings.Fields(ln), " ")
		if ln != "" {
			out = append(out, ln)
		}
	}
	return strings.Join(out, "\n")
}

func truncateRunes(s string, max int) (string, bool) {
	if utf8.RuneCountInString(s) <= max {
		return s, false
	}
	r := []rune(s)
	return string(r[:max]), true
}
