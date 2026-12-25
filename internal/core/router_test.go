package core

import (
	"context"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/imoling/iml-switchboard/internal/config"
)

type fakeDriver struct {
	id     LaneID
	fail   error
	calls  int
	health Health
	tools  json.RawMessage // 模型要应用去跑的工具
	effort string          // 最近一次调用带的思考强度
}

func (f *fakeDriver) ID() LaneID { return f.id }
func (f *fakeDriver) Run(ctx context.Context, t *Task, tg Target, emit func(Event)) (*Result, error) {
	f.calls++
	f.effort = tg.Effort
	if f.fail != nil {
		return nil, f.fail
	}
	return &Result{Text: "ok from " + tg.Model, Model: tg.Model, ToolCalls: f.tools, Usage: Usage{InputTokens: 100, OutputTokens: 50, CostUSD: 0.001}}, nil
}
func (f *fakeDriver) Health(ctx context.Context) Health {
	if f.health.Status == "" {
		return Health{Status: "ok"}
	}
	return f.health
}

func newTestRouter(t *testing.T) (*Router, *fakeDriver, *fakeDriver) {
	t.Helper()
	dir := t.TempDir()
	t.Setenv("IMLS_DATA_DIR", dir)
	cs, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = cs.Update(func(c *config.Config) error {
		c.API = []config.APIAccount{{ID: "zhipu-1", Provider: "zhipu", Enabled: true, Currency: "CNY",
			Models: map[string][]string{"low": {"glm-5.3-flash"}, "mid": {"glm-5.3"}, "high": {}}}}
		return nil
	})
	l, err := OpenLedger(filepath.Join(dir, "ledger.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { l.Close() })
	reg := NewRegistry(1.0 / 7.1)
	r := NewRouter(cs, l, reg, NewQuotaManager(l, func() float64 { return 70 }))
	claude := &fakeDriver{id: LaneClaudeSub}
	api := &fakeDriver{id: LaneAPI}
	r.Register(claude)
	r.Register(api)
	r.Register(&fakeDriver{id: LaneCodexSub})
	return r, claude, api
}

func TestDecideAndRun(t *testing.T) {
	r, claude, api := newTestRouter(t)
	call, res, err := r.Run(context.Background(), &Task{Prompt: "把这段话翻译成英文：你好", Source: "cli"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if call.Lane != LaneAPI || call.Tier != TierLow || api.calls != 1 || claude.calls != 0 {
		t.Fatalf("低档应走按量付费：%+v", call)
	}
	if res.Text == "" || call.BaselineCostUSD <= call.CostUSD {
		t.Fatalf("基线应高于实际：%+v", call)
	}
	call, _, err = r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Source: "cli"}, nil)
	if err != nil || call.Lane != LaneClaudeSub || call.Model != "opus" {
		t.Fatalf("高档应走 Claude 订阅 opus：%+v %v", call, err)
	}
	call, _, _ = r.Run(context.Background(), &Task{Prompt: "/fable 这个系统的架构怎么设计", Source: "cli"}, nil)
	if call.Tier != TierTop || call.Model != "fable" {
		t.Fatalf("显式 /fable 应走顶配：%+v", call)
	}
}

func TestFallbackOnRateLimit(t *testing.T) {
	r, claude, api := newTestRouter(t)
	claude.fail = &ErrRateLimited{Lane: LaneClaudeSub, Detail: "resets in 1h"}
	// code_small 的偏好是 api 优先，这里用架构设计（claude 优先）测回退
	_ = r.cfg.Update(func(c *config.Config) error {
		c.API[0].Models["high"] = []string{"glm-5.3"}
		return nil
	})
	call, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Source: "cli"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if call.Lane != LaneAPI || call.FallbackFrom != "opus" || api.calls != 1 {
		t.Fatalf("应从 opus 降级到按量付费：%+v", call)
	}
	if cooling, _, _ := r.quota.Cooling(LaneClaudeSub); !cooling {
		t.Fatal("Claude 订阅应进入冷却")
	}
	d := r.Decide(&Task{Prompt: "这个系统的架构怎么设计"})
	if d.Candidates[0].Skipped == "" {
		t.Fatalf("冷却中的候选应被标注：%+v", d.Candidates)
	}
}

// 限流换候选时每个候选都报一次开始，ID 相同，界面才知道请求换到了哪个渠道
func TestAttemptReportedPerCandidate(t *testing.T) {
	r, claude, _ := newTestRouter(t)
	claude.fail = &ErrRateLimited{Lane: LaneClaudeSub, Detail: "resets in 1h"}
	_ = r.cfg.Update(func(c *config.Config) error {
		c.API[0].Models["high"] = []string{"glm-5.3"}
		return nil
	})
	var lanes []LaneID
	var ids []string
	var ats []Attempt
	r.OnAttempt(func(task *Task, c Target, a Attempt) {
		lanes = append(lanes, c.Lane)
		ids = append(ids, task.ID)
		ats = append(ats, a)
	})
	if _, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Source: "cli"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(lanes) != 2 || lanes[0] != LaneClaudeSub || lanes[1] != LaneAPI || ids[0] == "" || ids[0] != ids[1] {
		t.Fatalf("开始事件不对：%v %v", lanes, ids)
	}
	// 学院页靠 N 认出换人、靠 Tier 把信送到对的楼层
	if ats[0].N != 1 || ats[1].N != 2 || ats[0].Tier == "" || ats[0].RuleTier != "" {
		t.Fatalf("候选上下文不对：%+v", ats)
	}
}

// 学院页靠 call 事件里的工具个数演「请应用跑工具」、靠 too_long 演「信太厚」：这两个只在事件里，不入库
func TestCallCarriesToolCallsAndTooLong(t *testing.T) {
	r, claude, _ := newTestRouter(t)
	claude.tools = json.RawMessage(`[{"id":"a","type":"function"},{"id":"b","type":"function"}]`)
	var got []*Call
	r.OnCall(func(c *Call) { got = append(got, r.Decorate(c)) })
	if _, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Source: "cli"}, nil); err != nil {
		t.Fatal(err)
	}
	if len(got) != 1 || got[0].ToolCalls != 2 {
		t.Fatalf("工具个数没带上：%+v", got)
	}
	call := &Call{ID: "x"}
	r.fail(call, &Task{}, Target{}, &ErrContextTooLong{Tokens: 3_000_000, MaxWindow: 1_000_000}, time.Now())
	if !call.TooLong {
		t.Fatal("太长的失败要标上 too_long")
	}
}

// 兼容入口退回的请求不进记录，只发一个钩子给界面演「信太厚」
func TestBounceHook(t *testing.T) {
	r, _, _ := newTestRouter(t)
	var got error
	r.OnBounce(func(_ *Task, err error) { got = err })
	r.Bounce(&Task{Host: "codex"}, &ErrContextTooLong{Tokens: 2_000_000, MaxWindow: 200_000})
	r.Bounce(&Task{Host: "codex"}, nil)
	var tl *ErrContextTooLong
	if !errors.As(got, &tl) || tl.Tokens != 2_000_000 {
		t.Fatalf("钩子没收到：%v", got)
	}
}

// 账号本身有问题（比如 WinWork 没开）：这个账号先歇着，请求换下一个候选，不能整轮失败
func TestAccountErrorMovesOn(t *testing.T) {
	r, _, api := newTestRouter(t)
	api.fail = &ErrProvider{Summary: "WinWork 没打开：打开后重试", Retryable: true, Account: true, Cooldown: 30 * time.Second}
	call, _, err := r.Run(context.Background(), &Task{Prompt: "你好", Tier: TierMid, Source: "cli"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if api.calls == 0 || call.Lane == LaneAPI {
		t.Fatalf("要换到别的渠道：api=%d %+v", api.calls, call)
	}
	acc := r.cfg.Get().API[0]
	if cooling, _, why := r.quota.Cooling(LaneID("acct:" + acc.ID)); !cooling || why != "WinWork 没打开：打开后重试" {
		t.Fatalf("账号要歇着：%v %q", cooling, why)
	}
}

// 订阅没登录时路由直接跳过，不去试一个必然失败的渠道
func TestSignedOutSubscriptionSkipped(t *testing.T) {
	r, claude, _ := newTestRouter(t)
	claude.health = Health{Status: "warn", Detail: "claude 还没登录过", SignedOut: true}
	d := r.Decide(&Task{Prompt: "这个系统的架构怎么设计"})
	for _, c := range d.Candidates {
		if c.Lane == LaneClaudeSub && c.Skipped == "" {
			t.Fatalf("没登录的订阅要跳过：%+v", c)
		}
	}
}

// 点名的型号在某个按量付费账号里（自定义服务的 gpt-6.1-sol）：发给那个账号，不能按厂商猜成 ChatGPT 订阅
func TestPinnedAccountModelBeatsProvider(t *testing.T) {
	r, _, api := newTestRouter(t)
	_ = r.cfg.Update(func(c *config.Config) error {
		c.API = append(c.API, config.APIAccount{ID: "custom-1", Provider: "custom", Enabled: true, Models: map[string][]string{},
			Discovered: []config.DiscoveredModel{{ID: "gpt-6.1-sol", Name: "GPT-6.1 Sol"}}})
		return nil
	})
	tools := json.RawMessage(`[{"type":"function","function":{"name":"x"}}]`)
	call, _, err := r.Run(context.Background(), &Task{Prompt: "你好", Model: "gpt-6.1-sol", Tools: tools, Source: "cli"}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if call.Lane != LaneAPI || call.Model != "gpt-6.1-sol" || api.calls != 1 {
		t.Fatalf("要发到账号上：%+v", call)
	}

	// 账号里没有、按厂商猜成订阅的点名：带工具时跳过，不去调命令行
	d := r.Decide(&Task{Prompt: "你好", Model: "gpt-6-astra", Tools: tools})
	if d.Candidates[0].Model != "gpt-6-astra" || d.Candidates[0].Skipped != "带工具" {
		t.Fatalf("订阅接不了工具要跳过：%+v", d.Candidates[0])
	}
}

func TestToolsSkipSubscription(t *testing.T) {
	r, claude, api := newTestRouter(t)
	_ = r.cfg.Update(func(c *config.Config) error { c.API[0].Models["high"] = []string{"glm-5.3"}; return nil })
	call, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Tools: []byte(`[{"type":"function"}]`), Source: "facade"}, nil)
	if err != nil || call.Lane != LaneAPI || claude.calls != 0 || api.calls != 1 {
		t.Fatalf("带工具不能走订阅：%+v %v", call, err)
	}
}

// 高档没配按量付费模型时，带工具的请求降到有模型的档位，而不是报「没有可用的模型」
func TestToolsFallBackToLowerTier(t *testing.T) {
	r, claude, api := newTestRouter(t)
	call, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Tools: []byte(`[{"type":"function"}]`), Source: "facade"}, nil)
	if err != nil || call.Lane != LaneAPI || call.Model != "glm-5.3" || claude.calls != 0 || api.calls != 1 {
		t.Fatalf("高档无按量付费模型时应降到中档：%+v %v", call, err)
	}
}

// 宿主包装过的出图请求：媒体提示词和记录摘录都要是剥干净的原话
func TestMediaPromptStripped(t *testing.T) {
	r, _, _ := newTestRouter(t)
	task := &Task{Prompt: "<system-reminder data-role=\"x\">环境信息</system-reminder>\n画一张海报", Source: "facade"}
	d := r.Decide(task)
	if d.Kind != KindImage || task.Prompt != "画一张海报" {
		t.Fatalf("应判为生图且提示词剥干净：kind=%s prompt=%q", d.Kind, task.Prompt)
	}
	// 宿主转述的会话内容（WorkBuddy 的辅助请求）不能再出一张
	quoted := &Task{Prompt: "<session>\n画一张海报\n</session>", Source: "facade"}
	if d := r.Decide(quoted); d.Kind != KindText {
		t.Fatalf("转述的会话不该当媒体任务：%+v", d.Reason)
	}
}

// 点名的型号不在判出来的档位里：临时候选要带账号，且不再请低档模型判档
func TestPinnedModelCarriesAccount(t *testing.T) {
	r, _, api := newTestRouter(t)
	_ = r.cfg.Update(func(c *config.Config) error { c.API[0].Models["high"] = []string{"glm-5.3-pro"}; return nil })
	call, _, err := r.Run(context.Background(), &Task{Prompt: "翻译：hello", Model: "glm-5.3-pro", Source: "facade", Tools: []byte(`[{"type":"function"}]`)}, nil)
	if err != nil || api.calls != 1 || call.Provider != "zhipu" || call.Model != "glm-5.3-pro" || len(call.Candidates) == 0 || call.Candidates[0].AccountID != "zhipu-1" {
		t.Fatalf("点名型号应带上账号：%+v %v", call, err)
	}
	for _, why := range call.Reason {
		if strings.Contains(why, "判档用") {
			t.Fatalf("点名了型号不该再判档：%v", call.Reason)
		}
	}
}

func TestNonRetryableStops(t *testing.T) {
	r, claude, api := newTestRouter(t)
	claude.fail = &ErrProvider{Summary: "内容未通过审核", Retryable: false}
	_ = r.cfg.Update(func(c *config.Config) error { c.API[0].Models["high"] = []string{"glm-5.3"}; return nil })
	_, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Source: "cli"}, nil)
	if err == nil || api.calls != 0 {
		t.Fatalf("不可重试的错误不应换候选：%v %d", err, api.calls)
	}
	calls, _ := r.ledger.List(ListFilter{})
	if len(calls) != 1 || calls[0].OK {
		t.Fatalf("失败也要记账：%+v", calls)
	}
}

func TestLedgerAggregateAndEscalate(t *testing.T) {
	r, _, _ := newTestRouter(t)
	for i := 0; i < 6; i++ {
		call, _, _ := r.Run(context.Background(), &Task{Prompt: "把这段话翻译成英文：你好", Source: "cli"}, nil)
		if _, n, _ := r.Escalate(call.ID); i == 5 && n != 6 {
			t.Fatalf("判低计数错误 %d", n)
		}
	}
	ov, err := r.ledger.Aggregate(7, r.loc)
	if err != nil || ov.Calls != 6 || ov.EscalationRate != 100 || ov.EscalationHot != "rewrite" {
		t.Fatalf("%+v %v", ov, err)
	}
	sug, _ := r.Suggestions()
	if len(sug) != 1 || sug[0].ToTier != TierMid {
		t.Fatalf("应建议 rewrite 升到中档：%+v", sug)
	}
	if err := r.ApplySuggestion("rewrite", "accept"); err != nil {
		t.Fatal(err)
	}
	for _, tt := range r.cfg.Get().Routing.TaskTable {
		if tt.Type == "rewrite" && tt.Tier != "mid" {
			t.Fatal("采纳后应为中档")
		}
	}
	_ = os.Remove(filepath.Join(config.DataDir(), "x"))
}

func TestErrors(t *testing.T) {
	var e error = &ErrRateLimited{Lane: LaneClaudeSub, Detail: "x"}
	var rl *ErrRateLimited
	if !errors.As(e, &rl) {
		t.Fatal("errors.As")
	}
}

func TestPinnedLaneAndModel(t *testing.T) {
	r, claude, api := newTestRouter(t)
	_ = r.cfg.Update(func(c *config.Config) error { c.API[0].Models["high"] = []string{"glm-5.3"}; return nil })
	call, _, err := r.Run(context.Background(), &Task{Prompt: "这个系统的架构怎么设计", Lane: LaneAPI, Source: "quick"}, nil)
	if err != nil || call.Lane != LaneAPI || claude.calls != 0 {
		t.Fatalf("点名按量付费应只走按量付费：%+v %v", call, err)
	}
	call, _, err = r.Run(context.Background(), &Task{Prompt: "翻译：hi", Model: "sonnet", Source: "quick"}, nil)
	if err != nil || call.Model != "sonnet" || api.calls != 1 {
		t.Fatalf("点名模型应优先：%+v %v", call, err)
	}
}

func TestQuotaObserveMerge(t *testing.T) {
	r, _, _ := newTestRouter(t)
	q := r.quota
	q.Observe(LaneClaudeSub, []QuotaWindow{{Window: "5h", Pct: 7}, {Window: "week", Pct: 18}, {Window: "week_fable", Pct: 34}})
	q.Observe(LaneClaudeSub, []QuotaWindow{{Window: "5h", Pct: 9}, {Window: "week", Pct: 19}})
	ws := q.Windows(LaneClaudeSub, map[string]string{"top": "fable"})
	got := map[string]QuotaWindow{}
	for _, w := range ws {
		got[w.Window] = w
	}
	if got["5h"].Pct != 9 || got["week_fable"].Pct != 34 || got["week_fable"].Estimated || got["week_fable"].Label != "其中 Fable" {
		t.Fatalf("合并后应保留 Fable 窗口：%+v", ws)
	}
	if !q.fableStale(LaneCodexSub) {
		t.Fatal("没有观测过的渠道应视为过期")
	}
}

// 订阅出图走本机 Codex：没登录时算没有模型服务，不当候选去试
func TestCodexImageNeedsSignIn(t *testing.T) {
	r, _, _ := newTestRouter(t)
	codex := &fakeDriver{id: LaneCodexSub, health: Health{Status: "warn", Detail: "Codex 还没登录", SignedOut: true}}
	r.Register(codex)
	found := false
	for _, c := range r.MediaModels(KindImage) {
		if c.Provider == "codex" {
			found = true
			if !c.NoService || c.Skipped == "" {
				t.Fatalf("没登录的 Codex 不能算可用：%+v", c)
			}
		}
	}
	if !found {
		t.Skip("默认出图表里没有订阅出图")
	}
}

// 思考强度：应用端显式指定优先，未指定时回退到模型服务设置
func TestEffortFollowsService(t *testing.T) {
	r, _, api := newTestRouter(t)
	if _, _, err := r.Run(context.Background(), &Task{Prompt: "把这段话翻译成英文：你好", Source: "cli"}, nil); err != nil {
		t.Fatal(err)
	}
	if api.effort != "" {
		t.Fatalf("没设思考强度时不该带：%q", api.effort)
	}
	_ = r.Config().Update(func(c *config.Config) error { c.API[0].Effort = "low"; return nil })
	if _, _, err := r.Run(context.Background(), &Task{Prompt: "把这段话翻译成英文：再见", Source: "cli"}, nil); err != nil {
		t.Fatal(err)
	}
	if api.effort != "low" {
		t.Fatalf("账号设了轻度，调用应带 low：%q", api.effort)
	}
	if _, _, err := r.Run(context.Background(), &Task{Prompt: "把这段话翻译成英文：早安", Source: "facade", Effort: "high"}, nil); err != nil {
		t.Fatal(err)
	}
	if api.effort != "high" {
		t.Fatalf("应用端指定了 high，应覆盖账号的 low：%q", api.effort)
	}
}

func TestDisabledVideoRowOnlyStopsAutoRouting(t *testing.T) {
	r, _, _ := newTestRouter(t)
	r.Register(&fakeDriver{id: LaneMedia})
	_ = r.Config().Update(func(c *config.Config) error {
		c.API = append(c.API, config.APIAccount{ID: "ark-1", Provider: "ark", Enabled: true, Currency: "CNY", AllowPaid: true})
		for i := range c.Routing.TaskTable {
			if c.Routing.TaskTable[i].Type == "video" {
				c.Routing.TaskTable[i].Disabled = true
			}
		}
		return nil
	})

	d := r.Decide(&Task{Prompt: "做一个 5 秒的产品介绍视频", Source: "facade"})
	if d.Kind == KindVideo {
		t.Fatalf("关闭 video 行后，自然语言请求不应自动转到 video：%+v", d)
	}

	dJudged := r.Decide(&Task{Prompt: "帮我弄一个海边日落", Source: "facade", Judged: "video"})
	if dJudged.Kind == KindVideo {
		t.Fatalf("关闭 video 行后，低档模型判档也不应转到 video：%+v", dJudged)
	}
	if !strings.Contains(strings.Join(dJudged.Reason, " "), "已关闭") {
		t.Fatalf("Reason 应记录已关闭自动路由：%v", dJudged.Reason)
	}

	dExplicit := r.Decide(&Task{Prompt: "做一个 5 秒的海浪视频", Kind: KindVideo, Source: "mcp"})
	if dExplicit.Kind != KindVideo {
		t.Fatalf("关闭 video 行后，MCP 显式调用仍应走 KindVideo：%+v", dExplicit)
	}
}
