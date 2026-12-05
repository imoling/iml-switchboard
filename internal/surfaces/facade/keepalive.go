package facade

import (
	"fmt"
	"net/http"
	"sync"
	"time"
)

// keepaliveEvery 是流式回复里没有新内容时多久发一次保活。模型闷头写一个大工具调用时可能几分钟不出字，
// Claude Code 默认 5 分钟收不到字节就断开（CLAUDE_STREAM_IDLE_TIMEOUT_MS），中间的代理往往更短
var keepaliveEvery = 15 * time.Second

const (
	// anthPing 是 Anthropic 流里的保活事件，官方接口也发
	anthPing = "event: ping\ndata: {\"type\":\"ping\"}\n\n"
	// sseComment 是 SSE 注释行，按规范客户端一律忽略；OpenAI 格式的两个接口没有 ping 事件，用它保活
	sseComment = ": keepalive\n\n"
)

// sseWriter 让正文和保活从两个协程写同一个流时不交错，停掉之后保活不再写。
type sseWriter struct {
	mu      sync.Mutex
	w       http.ResponseWriter
	fl      http.Flusher
	last    time.Time
	stopped bool
	done    chan struct{}
}

func newSSE(w http.ResponseWriter) *sseWriter {
	fl, _ := w.(http.Flusher)
	return &sseWriter{w: w, fl: fl, last: time.Now(), done: make(chan struct{})}
}

// write 写一段完整的 SSE 文本并立刻刷出去。
func (s *sseWriter) write(format string, a ...any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.put(fmt.Sprintf(format, a...))
}

func (s *sseWriter) put(text string) {
	fmt.Fprint(s.w, text)
	if s.fl != nil {
		s.fl.Flush()
	}
	s.last = time.Now()
}

// keepalive 开始保活：超过 keepaliveEvery 没写东西就写一次 ping。
func (s *sseWriter) keepalive(ping string) {
	go func() {
		t := time.NewTicker(keepaliveEvery / 3)
		defer t.Stop()
		for {
			select {
			case <-s.done:
				return
			case <-t.C:
				s.mu.Lock()
				if !s.stopped && time.Since(s.last) >= keepaliveEvery {
					s.put(ping)
				}
				s.mu.Unlock()
			}
		}
	}()
}

// stop 停掉保活。在写结尾事件之前调；返回后保证不会再冒出 ping。可以重复调。
func (s *sseWriter) stop() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.stopped {
		s.stopped = true
		close(s.done)
	}
}
