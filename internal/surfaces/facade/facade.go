// Package facade 是 OpenAI 兼容门面：/v1/models、/v1/chat/completions、/v1/images/generations。
// 给 WorkBuddy 的自定义模型和 Hermes 的 image_gen.openai.base_url 用。
package facade

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"github.com/imoling/iml-switchboard/internal/config"
	"io"
	"net/http"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/imoling/iml-switchboard/internal/core"
)

// Server 是门面处理器。
type Server struct {
	router *core.Router
	key    func() string
	// MediaURL 把产物路径换成本机可访问的地址；返回空串表示这个文件不对外提供
	MediaURL func(path string) string
}

// New 创建门面。key 返回当前 facade_key。
func New(r *core.Router, key func() string) *Server { return &Server{router: r, key: key} }

// Routes 注册。
func (s *Server) Routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/models", s.auth(s.models))
	mux.HandleFunc("POST /v1/chat/completions", s.auth(s.chat))
	mux.HandleFunc("POST /v1/images/generations", s.auth(s.images))
	mux.HandleFunc("POST /v1/responses", s.auth(s.responses))
	mux.HandleFunc("POST /v1/messages", s.auth(s.messages))
	mux.HandleFunc("POST /v1/messages/count_tokens", s.auth(s.countTokens))
}

func (s *Server) auth(fn http.HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		got := strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer ")
		if got == "" {
			got = r.Header.Get("x-api-key") // Anthropic 协议的宿主用这个头
		}
		host, ok := config.CheckHostKey(got, s.key())
		if !ok {
			if strings.HasPrefix(r.URL.Path, "/v1/messages") {
				anthErr(w, 401, "authentication_error", "密钥不对：到设置里复制门面密钥")
				return
			}
			oaiErr(w, 401, "invalid_api_key", "密钥不对：到设置里复制门面密钥")
			return
		}
		r.Header.Del(keyHostHeader) // 只信密钥里的标记，客户端自己带的不算
		if host != "" {
			r.Header.Set(keyHostHeader, host)
		}
		fn(w, r)
	}
}

// finishReason 把供应商的结束原因转给宿主；有工具调用时必须是 tool_calls，宿主才会去执行工具。
func finishReason(res *core.Result) string {
	switch {
	case res == nil:
		return "stop"
	case len(res.ToolCalls) > 0:
		return "tool_calls"
	case res.FinishReason == "length":
		return "length"
	}
	return "stop"
}

// contextTooLong 用 OpenAI 的标准错误码回，宿主据此自己压缩对话再重试。
// 有的宿主不看错误码、按文字匹配（OpenClaw 认 "context length exceeded"、"maximum context length" 这类说法），
// 所以文字开头照抄 OpenAI 的经典句子，中文说明放后面。
func contextTooLong(w http.ResponseWriter, err error) {
	msg := err.Error()
	var tl *core.ErrContextTooLong
	if errors.As(err, &tl) {
		msg = fmt.Sprintf("This model's maximum context length is %d tokens. However, your messages resulted in about %d tokens. Please reduce the length of the messages (context length exceeded). %s",
			tl.Usable(), tl.Tokens, err.Error())
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(400)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": "invalid_request_error", "param": "messages", "code": "context_length_exceeded"}})
}

func oaiErr(w http.ResponseWriter, code int, typ, msg string) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(code)
	_ = json.NewEncoder(w).Encode(map[string]any{"error": map[string]any{"message": msg, "type": typ, "code": typ}})
}

func (s *Server) models(w http.ResponseWriter, r *http.Request) {
	now := time.Now().Unix()
	w.Header().Set("Content-Type", "application/json")
	item := func(id, name, owner string) map[string]any {
		// OpenAI 和 Anthropic 两种列表格式的字段都给，宿主各取所需
		return map[string]any{"id": id, "object": "model", "type": "model", "created": now, "created_at": time.Unix(now, 0).UTC().Format(time.RFC3339), "owned_by": owner, "display_name": name}
	}
	// Claude Desktop 只收 Claude 家的型号名，有一个不合规整张表都作废，只给它借的名字
	if hostOf(r) == "claude_desktop" {
		var data []map[string]any
		for _, m := range core.DesktopModels {
			data = append(data, item(m.ID, m.Label, "iml-switchboard"))
		}
		_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "has_more": false})
		return
	}
	var data []map[string]any
	for _, m := range core.RouterModels {
		data = append(data, item(m.ID, m.Name, "iml-switchboard"))
	}
	data = append(data, item("router-sub", "Switchboard 订阅优先", "iml-switchboard"))
	// 按量付费账号里配好的型号也列出来，宿主能直接点名
	seen := map[string]bool{}
	for _, acc := range s.router.Config().Get().API {
		if !acc.Enabled {
			continue
		}
		for _, tier := range []string{"high", "mid", "low"} {
			for _, m := range acc.Models[tier] {
				if !seen[m] {
					seen[m] = true
					data = append(data, item(m, s.router.Registry().Display(m), acc.Provider))
				}
			}
		}
	}
	_ = json.NewEncoder(w).Encode(map[string]any{"object": "list", "data": data, "has_more": false})
}

type oaiMessage struct {
	Role       string          `json:"role"`
	Content    json.RawMessage `json:"content"`
	ToolCalls  json.RawMessage `json:"tool_calls"`
	ToolCallID string          `json:"tool_call_id"`
	Name       string          `json:"name"`
}

type chatReq struct {
	Model           string          `json:"model"`
	Messages        []oaiMessage    `json:"messages"`
	Stream          bool            `json:"stream"`
	Tools           json.RawMessage `json:"tools"`
	ToolChoice      json.RawMessage `json:"tool_choice"`
	MaxTokens       int             `json:"max_tokens"`
	User            string          `json:"user"`
	ReasoningEffort string          `json:"reasoning_effort"`
	Reasoning       *struct {
		Effort string `json:"effort"`
	} `json:"reasoning"`
}

// 把 OpenAI 的 content（字符串或分段数组）拍平成文本 + 图片列表。
func flatten(raw json.RawMessage) (string, []string) {
	var s string
	if json.Unmarshal(raw, &s) == nil {
		return s, nil
	}
	var parts []struct {
		Type     string `json:"type"`
		Text     string `json:"text"`
		ImageURL struct {
			URL string `json:"url"`
		} `json:"image_url"`
	}
	if json.Unmarshal(raw, &parts) != nil {
		return string(raw), nil
	}
	var sb strings.Builder
	var imgs []string
	for _, p := range parts {
		switch p.Type {
		case "text":
			sb.WriteString(p.Text)
		case "image_url":
			imgs = append(imgs, p.ImageURL.URL)
		}
	}
	return sb.String(), imgs
}

func (s *Server) chat(w http.ResponseWriter, r *http.Request) {
	var req chatReq
	if err := json.NewDecoder(io.LimitReader(r.Body, 16<<20)).Decode(&req); err != nil {
		oaiErr(w, 400, "invalid_request_error", "请求体不是合法 JSON")
		return
	}
	t := &core.Task{Kind: core.KindText, Source: "facade", Host: hostOf(r), Tools: req.Tools, ToolChoice: req.ToolChoice, MaxTokens: req.MaxTokens, Stream: req.Stream, SessionID: req.User}
	if e := config.NormalizeEffort(req.ReasoningEffort); e != "" {
		t.Effort = e
	} else if req.Reasoning != nil {
		t.Effort = config.NormalizeEffort(req.Reasoning.Effort)
	}
	hasTools := len(req.Tools) > 0 && string(req.Tools) != "null" && string(req.Tools) != "[]"
	if req.Model == "router-sub" && hasTools {
		oaiErr(w, 400, "invalid_request_error", "router-sub 只接不带工具的请求，带工具请改用 router-auto")
		return
	}
	if req.Model == "router-sub" {
		t.Lane = core.LaneClaudeSub
	}
	t.HostModel = req.Model
	if req.Model != "router-sub" {
		applyModelName(t, req.Model, s.accountModel) // 宿主在自己的模型列表里选了什么，就按什么来
	}
	// 带工具的智能体回合照样认一句直接的出图请求：宿主自带的出图工具往往另外收费，用户配好的渠道在这儿
	for _, m := range req.Messages {
		text, imgs := flatten(m.Content)
		if m.Role == "system" {
			t.System += text + "\n"
			continue
		}
		msg := core.Message{Role: m.Role, Content: text, Images: imgs, ToolCallID: m.ToolCallID, Name: m.Name}
		if len(m.ToolCalls) > 0 && string(m.ToolCalls) != "null" {
			msg.ToolCalls = m.ToolCalls
		}
		t.Messages = append(t.Messages, msg)
	}
	for i := len(t.Messages) - 1; i >= 0; i-- {
		if t.Messages[i].Role == "user" {
			t.Prompt = t.Messages[i].Content
			if len(t.Messages[i].Images) > 0 {
				t.ImagePath = t.Messages[i].Images[0]
				t.RefImages = t.Messages[i].Images[1:] // 出图时第二张起也当参考图
			}
			break
		}
	}
	if t.Prompt == "" {
		oaiErr(w, 400, "invalid_request_error", "没有用户消息")
		return
	}
	if t.SessionID == "" && len(t.Messages) > 1 {
		// 多轮对话没有 user 字段时，用首条消息做会话键，保证粘性
		t.SessionID = "facade:" + hash(t.Messages[0].Content)
	}
	// 流式一开始就回了 200，中途发现装不下就没法再报 400：先估一遍，谁都装不下就直接告诉宿主去压缩
	est := core.EstimateMessages(t.Messages)
	if err := s.router.FitsAny(est); err != nil {
		t.EstTokens = est
		s.router.Bounce(t, err)
		contextTooLong(w, err)
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Minute)
	defer cancel()
	id := "chatcmpl-" + core.NewID("")[1:]
	created := time.Now().Unix()
	if !req.Stream {
		call, res, err := s.router.Run(ctx, t, nil)
		var tl *core.ErrContextTooLong
		if errors.As(err, &tl) {
			contextTooLong(w, err)
			return
		}
		if err != nil {
			oaiErr(w, 502, "upstream_error", err.Error())
			return
		}
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("X-IMLS-Call-Id", call.ID)
		w.Header().Set("X-IMLS-Model", call.Model)
		msg := map[string]any{"role": "assistant", "content": s.replyText(call, res)}
		if len(res.ToolCalls) > 0 {
			msg["tool_calls"] = res.ToolCalls
			if res.Text == "" {
				msg["content"] = nil
			}
		}
		_ = json.NewEncoder(w).Encode(map[string]any{
			"id": id, "object": "chat.completion", "created": created, "model": call.Model,
			"choices": []map[string]any{{"index": 0, "message": msg, "finish_reason": finishReason(res)}},
			"usage":   map[string]int{"prompt_tokens": call.InputTokens, "completion_tokens": call.OutputTokens, "total_tokens": call.InputTokens + call.OutputTokens},
		})
		return
	}
	w.Header().Set("Content-Type", "text/event-stream")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(200)
	sse := newSSE(w)
	defer sse.stop()
	chunk := func(delta map[string]any, finish any) {
		b, _ := json.Marshal(map[string]any{"id": id, "object": "chat.completion.chunk", "created": created, "model": "router", "choices": []map[string]any{{"index": 0, "delta": delta, "finish_reason": finish}}})
		sse.write("data: %s\n\n", b)
	}
	sse.keepalive(sseComment)
	chunk(map[string]any{"role": "assistant", "content": ""}, nil)
	streamed := false
	call, res, err := s.router.Run(ctx, t, func(e core.Event) {
		if e.Type == "text_delta" && e.Text != "" {
			streamed = true
			chunk(map[string]any{"content": e.Text}, nil)
		}
	})
	sse.stop()
	if err != nil {
		b, _ := json.Marshal(map[string]any{"error": map[string]any{"message": err.Error(), "type": "upstream_error"}})
		sse.write("data: %s\n\n", b)
	} else {
		if text := s.replyText(call, res); !streamed && text != "" {
			chunk(map[string]any{"content": text}, nil)
		}
		if res != nil && len(res.ToolCalls) > 0 {
			// 工具调用在上游拼好后一次发出：流式格式要求每个调用带 index
			var calls []map[string]any
			_ = json.Unmarshal(res.ToolCalls, &calls)
			for i := range calls {
				calls[i]["index"] = i
			}
			chunk(map[string]any{"tool_calls": calls}, nil)
		}
		chunk(map[string]any{}, finishReason(res))
		_ = call
	}
	sse.write("data: [DONE]\n\n")
}

// replyText 是回给宿主的正文：文字照回；媒体产物没有正文，回路径，能对外提供的再加一行 Markdown 图片；
// 视频、动画没等到结果时回任务号。三种协议都要过这里，否则媒体结果到宿主那边是一条空回复。
func (s *Server) replyText(call *core.Call, res *core.Result) string {
	if res == nil {
		return ""
	}
	if res.Text != "" {
		return res.Text
	}
	if res.Path == "" {
		if res.JobID != "" {
			return fmt.Sprintf("已提交，任务号 %s；完成后到媒体库查看", res.JobID)
		}
		return ""
	}
	if call.Host == "codex" {
		// Codex 桌面应用的安全策略不让加载 http 图片，写本机文件地址它会自己读进来显示；路径只放进链接，不露明文
		u := (&url.URL{Scheme: "file", Path: res.Path}).String()
		label := "打开文件"
		if call.Kind == core.KindImage {
			label = "打开原图"
		}
		return "![](" + u + ")\n\n[" + label + "](" + u + ")"
	}
	line := fmt.Sprintf("已生成 %s（%s）", res.Path, s.router.Registry().Display(call.Model))
	if s.MediaURL != nil {
		if u := s.MediaURL(res.Path); u != "" {
			return "![](" + u + ")\n\n" + line
		}
	}
	return line
}

// accountModel 判断这个名字是不是某个在用的按量付费账号里的型号（档位里配的，或自定义服务报的）。
func (s *Server) accountModel(model string) bool {
	if model == "" {
		return false
	}
	for _, acc := range s.router.Config().Get().API {
		if !acc.Enabled {
			continue
		}
		for _, ms := range acc.Models {
			for _, m := range ms {
				if m == model {
					return true
				}
			}
		}
		for _, d := range acc.Discovered {
			if d.ID == model {
				return true
			}
		}
	}
	return false
}

func hash(s string) string {
	var h uint32 = 2166136261
	for i := 0; i < len(s); i++ {
		h ^= uint32(s[i])
		h *= 16777619
	}
	return fmt.Sprintf("%08x", h)
}

// keyHostHeader 放接入时写进密钥的宿主标记。它优先于 User-Agent：Claude Desktop 内嵌的 CLI 也自称 claude-cli。
const keyHostHeader = "X-IMLS-Key-Host"

func hostOf(r *http.Request) string {
	if h := r.Header.Get(keyHostHeader); h != "" {
		return h
	}
	ua := strings.ToLower(r.Header.Get("User-Agent"))
	switch {
	case strings.Contains(ua, "workbuddy"):
		return "workbuddy"
	case strings.Contains(ua, "claude-cli"):
		return "claude_code"
	case strings.Contains(ua, "codex"):
		return "codex"
	case strings.Contains(ua, "hermes"):
		return "hermes"
	}
	if h := r.Header.Get("X-IMLS-Host"); h != "" {
		return h
	}
	return "openai_compatible"
}

func (s *Server) images(w http.ResponseWriter, r *http.Request) {
	var req struct {
		Model          string `json:"model"`
		Prompt         string `json:"prompt"`
		Size           string `json:"size"`
		Quality        string `json:"quality"`
		N              int    `json:"n"`
		ResponseFormat string `json:"response_format"`
	}
	if err := json.NewDecoder(io.LimitReader(r.Body, 1<<20)).Decode(&req); err != nil {
		oaiErr(w, 400, "invalid_request_error", "请求体不是合法 JSON")
		return
	}
	tier := "" // 没说要什么质量就照分派里排的出图顺序
	switch strings.ToLower(req.Quality) {
	case "hd", "high":
		tier = "best"
	case "low", "standard":
		tier = "cheap"
	}
	t := &core.Task{Kind: core.KindImage, Prompt: req.Prompt, Size: req.Size, MediaTier: tier, Source: "facade", Host: hostOf(r)}
	// 点名了配置过的出图型号就用它；dall-e-3、router-* 这些通用名字照旧按档位
	for _, c := range s.router.MediaModels(core.KindImage) {
		if req.Model != "" && c.Model == req.Model {
			t.Model = req.Model
			break
		}
	}
	ctx, cancel := context.WithTimeout(r.Context(), 5*time.Minute)
	defer cancel()
	call, res, err := s.router.Run(ctx, t, nil)
	if err != nil {
		oaiErr(w, 502, "upstream_error", err.Error())
		return
	}
	data, err := os.ReadFile(res.Path)
	if err != nil {
		oaiErr(w, 500, "server_error", "产物读取失败")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("X-IMLS-Call-Id", call.ID)
	w.Header().Set("X-IMLS-Model", call.Model)
	_ = json.NewEncoder(w).Encode(map[string]any{"created": time.Now().Unix(), "data": []map[string]any{{"b64_json": base64.StdEncoding.EncodeToString(data), "revised_prompt": req.Prompt, "path": res.Path}}})
}
