package facade

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/imoling/iml-switchboard/internal/core"
)

// slow 模拟模型闷头写工具调用：很久不出字，最后一次交回结果
type slow struct{ fake }

func (s *slow) Run(ctx context.Context, t *core.Task, tg core.Target, emit func(core.Event)) (*core.Result, error) {
	select {
	case <-time.After(250 * time.Millisecond):
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	return &core.Result{Text: "写完了", Model: tg.Model}, nil
}

// 长时间没有新内容时三种流式接口都要发保活，免得应用按空闲超时断开；结尾事件之后不能再冒出保活
func TestStreamKeepalive(t *testing.T) {
	old := keepaliveEvery
	keepaliveEvery = 30 * time.Millisecond
	t.Cleanup(func() { keepaliveEvery = old })
	ts := setupWith(t, &slow{fake{id: core.LaneAPI}})
	tools := []map[string]any{{"name": "write_file", "input_schema": map[string]any{"type": "object"}}}
	_, body := postAnth(ts, "k", map[string]any{"model": "router-high", "max_tokens": 50, "stream": true, "tools": tools,
		"messages": []map[string]any{{"role": "user", "content": "写个文件"}}})
	if !strings.Contains(body, "event: ping") || strings.Contains(body[strings.Index(body, "event: message_stop"):], "ping") {
		t.Fatalf("Anthropic 流应在等待时发 ping、结尾之后不再发：\n%s", body)
	}
	_, body = post(ts, "/v1/chat/completions", "k", map[string]any{"model": "router-high", "stream": true,
		"tools": []map[string]any{{"type": "function"}}, "messages": []map[string]string{{"role": "user", "content": "写个文件"}}})
	if !strings.Contains(body, ": keepalive") || !strings.HasSuffix(strings.TrimSpace(body), "[DONE]") {
		t.Fatalf("对话接口应在等待时发注释行保活：\n%s", body)
	}
	_, body = post(ts, "/v1/responses", "k", map[string]any{"model": "router-high", "stream": true, "input": "写个文件"})
	if !strings.Contains(body, ": keepalive") || !strings.Contains(body, "response.completed") {
		t.Fatalf("Responses 接口应在等待时发注释行保活：\n%s", body)
	}
}
