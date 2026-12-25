// Package core 定义调度器的共享类型：任务、决策、渠道驱动接口。
// 渠道实现放在 internal/lanes/*，它们只依赖这里的接口，不反向依赖调度器。
package core

import (
	"context"
	"encoding/json"
	"fmt"
	"time"
)

// Kind 是任务种类。
type Kind string

const (
	KindText      Kind = "text"
	KindImage     Kind = "image"
	KindVideo     Kind = "video"
	KindAnimation Kind = "animation"
)

// Tier 是文本档位。路由规则只在 low / mid / high 里选；top（Fable）只由显式指令、重做、质量模式触发。
type Tier string

const (
	TierLow  Tier = "low"
	TierMid  Tier = "mid"
	TierHigh Tier = "high"
	TierTop  Tier = "top"
)

// LaneID 是渠道标识。
type LaneID string

const (
	LaneClaudeSub LaneID = "claude_sub"
	LaneCodexSub  LaneID = "codex_sub"
	LaneAgySub    LaneID = "agy_sub"
	LaneAPI       LaneID = "api"
	LaneMedia     LaneID = "media"
)

// Mode 是调度模式：省钱、均衡、质量。
type Mode string

const (
	ModeSave     Mode = "save"
	ModeBalanced Mode = "balanced"
	ModeQuality  Mode = "quality"
)

// Message 是对话消息的最小表示，门面接口会把 OpenAI 格式转成它。
type Message struct {
	Role    string `json:"role"`
	Content string `json:"content"`
	// Images 是本地文件路径或 data URL，按量付费渠道会转成供应商格式。
	Images []string `json:"images,omitempty"`
	// ToolImage 表示这条消息只是工具返回的图片，不是用户的要求：没有能看图的模型时可以去掉，不该让整轮失败。
	ToolImage bool `json:"-"`
	// 智能体回合的工具调用：助手消息带 ToolCalls（OpenAI 格式原样保留），工具消息带 ToolCallID。
	// 兼容入口必须原样转发，否则宿主的工具调用对不上号，智能体跑不起来。
	ToolCalls  json.RawMessage `json:"tool_calls,omitempty"`
	ToolCallID string          `json:"tool_call_id,omitempty"`
	Name       string          `json:"name,omitempty"`
}

// Task 是三个接入面统一后的请求。
type Task struct {
	ID         string          `json:"id"`
	Kind       Kind            `json:"kind"`
	Prompt     string          `json:"prompt"`
	Messages   []Message       `json:"messages,omitempty"` // 多轮时存在；Prompt 是最后一条用户消息
	System     string          `json:"system,omitempty"`
	Tools      json.RawMessage `json:"tools,omitempty"`       // OpenAI 格式的 tools，非空表示 has_tools
	ToolChoice json.RawMessage `json:"tool_choice,omitempty"` // 原样转发给按量付费渠道
	Tier       Tier            `json:"tier,omitempty"`        // 调用方显式指定的档位
	MediaTier  string          `json:"media_tier,omitempty"`  // cheap default best free
	Model      string          `json:"model,omitempty"`       // 调用方点名的模型
	Lane       LaneID          `json:"lane,omitempty"`        // 调用方点名的渠道
	SessionID  string          `json:"session_id,omitempty"`
	Source     string          `json:"source"` // mcp facade cli quick redo
	Host       string          `json:"host,omitempty"`
	HostModel  string          `json:"host_model,omitempty"` // 应用原样送来的型号名（门面请求的 model），算应用原价用
	Effort     string          `json:"effort,omitempty"`     // 应用端显式传入的推理强度，优先于模型服务静态设置
	Smart      bool            `json:"smart,omitempty"`      // 应用选了「智能分派」（router-smart）
	EstTokens  int             `json:"est_tokens"`
	// 媒体参数
	ImagePath     string    `json:"image_path,omitempty"`      // 视频的首帧；出图时也算一张参考图
	LastImagePath string    `json:"last_image_path,omitempty"` // 视频的尾帧（与首帧配合做首尾帧生视频）
	RefImages     []string  `json:"ref_images,omitempty"`      // 出图/出视频的参考图：本地路径、data URL 或 http 地址
	Seconds    int       `json:"seconds,omitempty"`
	Size       string    `json:"size,omitempty"`
	OutDir     string    `json:"out_dir,omitempty"`
	Engine     string    `json:"engine,omitempty"`
	ProjectDir string    `json:"project_dir,omitempty"` // 宿主的工作目录，媒体产物落到它的 assets/
	Stream     bool      `json:"stream,omitempty"`
	MaxTokens  int       `json:"max_tokens,omitempty"`
	CreatedAt  time.Time `json:"created_at"`
	// Judged 是低档模型给的档位（low mid high image video animation），只在规则拿不准时由 Run 填
	Judged       string  `json:"-"`
	JudgeCostUSD float64 `json:"-"` // 判档花的钱，记到这次请求上
	Ask          string  `json:"-"` // 用户原话：出图出视频时 Prompt 会改写成带上文的提示词，记录里仍记原话
}

// ImageRefs 是出图要参照的图：ImagePath 在前，去重。
func (t *Task) ImageRefs() []string {
	var out []string
	seen := map[string]bool{}
	for _, p := range append([]string{t.ImagePath}, t.RefImages...) {
		if p != "" && !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	return out
}

// FreshTurn 表示最后一条是用户刚说的话，不是工具结果：智能体回合中途接着跑工具时，最后一条用户消息还是开头那句，
// 不能每一轮都按它再出一张图。
func (t *Task) FreshTurn() bool {
	if len(t.Messages) == 0 {
		return true
	}
	last := t.Messages[len(t.Messages)-1]
	// Claude Code 会把提醒块和工具结果放进同一条用户消息：剥掉提醒块什么都不剩，就不是用户说的话
	return last.Role == "user" && !last.ToolImage && StripInjected(last.Content) != ""
}

// HasTools 表示调用方传了工具定义；这类请求不能走订阅渠道。
func (t *Task) HasTools() bool {
	return len(t.Tools) > 0 && string(t.Tools) != "null" && string(t.Tools) != "[]"
}

// Target 是一个候选执行目标。
type Target struct {
	Lane       LaneID  `json:"lane"`
	Provider   string  `json:"provider"`
	Model      string  `json:"model"`
	AccountID  string  `json:"account_id,omitempty"`
	EstCostUSD float64 `json:"est_cost_usd"`
	Skipped    string  `json:"skipped,omitempty"` // 非空表示被跳过及原因
	Tier       Tier    `json:"tier,omitempty"`    // 提档或降档补进来的候选标上自己那一档；空表示就是决策的那一档
	Why        string  `json:"-"`                 // 换了档时记进理由的话；空用「X都用不了，改用Y」
	NoService  bool    `json:"-"`                 // 没有能用的模型服务（没装、没登录、没添加账号）；候选表里不列出来
	Effort     string  `json:"-"`                 // 思考强度 none low medium high xhigh max；空表示跟着服务自己的默认
}

// Decision 是路由结果。
type Decision struct {
	TaskType   string   `json:"task_type"`
	Kind       Kind     `json:"kind"`
	Tier       Tier     `json:"tier,omitempty"`
	MediaTier  string   `json:"media_tier,omitempty"`
	Candidates []Target `json:"candidates"`
	Reason     []string `json:"reason"`
	Sticky     bool     `json:"sticky,omitempty"`
	// Unsure 表示规则拿不准：落到短问答或启发式兜底，且没有显式指令、没指定档位
	Unsure bool `json:"unsure,omitempty"`
	// Auto 表示档位是自动判的：没有显式指令，调用方也没指定档位、型号、渠道
	Auto bool `json:"-"`
	// Smart 是智能分派的明细：Jev 给每个候选的概率、档位系数、最后的分数
	Smart *SmartPick `json:"smart,omitempty"`
}

// Usage 是一次执行的用量与费用。
type Usage struct {
	InputTokens     int     `json:"input_tokens,omitempty"`
	OutputTokens    int     `json:"output_tokens,omitempty"`
	CacheReadTokens int     `json:"cache_read_tokens,omitempty"`
	Units           float64 `json:"units,omitempty"` // 图片张数 / 视频秒数
	Unit            string  `json:"unit,omitempty"`  // image second
	CostUSD         float64 `json:"cost_usd"`
	CostNative      float64 `json:"cost_native,omitempty"`
	Currency        string  `json:"currency,omitempty"`
	QuotaUnits      float64 `json:"quota_units,omitempty"` // 订阅渠道的额度占用估算
}

// Event 是执行过程中的流式事件。
type Event struct {
	Type string `json:"type"` // text_delta media job done error status
	Text string `json:"text,omitempty"`
	Path string `json:"path,omitempty"`
	Job  *Job   `json:"job,omitempty"`
	Err  string `json:"error,omitempty"`
}

// Result 是执行的最终结果。
type Result struct {
	Text  string          `json:"text,omitempty"`
	Path  string          `json:"path,omitempty"`
	JobID string          `json:"job_id,omitempty"`
	Model string          `json:"model"`
	Usage Usage           `json:"usage"`
	Raw   json.RawMessage `json:"-"`
	// ToolCalls 是模型要宿主去调的工具（OpenAI 格式数组），FinishReason 是供应商给的结束原因（stop、tool_calls、length）。
	ToolCalls    json.RawMessage `json:"tool_calls,omitempty"`
	FinishReason string          `json:"finish_reason,omitempty"`
}

// Job 是异步媒体任务（视频、动画）。
type Job struct {
	ID            string    `json:"id"`
	Kind          Kind      `json:"kind"`
	Status        string    `json:"status"` // queued submitted running done failed canceled timeout
	Progress      float64   `json:"progress"`
	ETASeconds    int       `json:"eta_seconds,omitempty"`
	Provider      string    `json:"provider"`
	Model         string    `json:"model"`
	PromptExcerpt string    `json:"prompt_excerpt"`
	ResultPath    string    `json:"result_path,omitempty"`
	Error         string    `json:"error,omitempty"`
	CostUSD       float64   `json:"cost_usd,omitempty"`
	CallID        string    `json:"call_id"`
	CodeDir       string    `json:"code_dir,omitempty"` // 动画：Remotion 工程目录
	RetryOptions  []Target  `json:"retry_options,omitempty"`
	CreatedAt     time.Time `json:"created_at"`
	UpdatedAt     time.Time `json:"updated_at"`
	// 内部字段
	ProviderRef string `json:"-"`
	Task        *Task  `json:"-"`
}

// Health 是渠道的即时健康状态。
type Health struct {
	Status string `json:"status"` // ok warn missing error cooldown disabled
	Detail string `json:"detail"`
	// Plan 是套餐名（Max 20x、Pro、免费版…），只做展示
	Plan string `json:"plan,omitempty"`
	// 订阅渠道的额度窗口估算
	Quota         []QuotaWindow `json:"quota,omitempty"`
	CooldownUntil time.Time     `json:"cooldown_until,omitempty"`
	// SignedOut 表示订阅没登录：一点额度都用不了，界面上不显示，路由也不去试；登录后自动出现
	SignedOut bool `json:"signed_out,omitempty"`
}

// QuotaWindow 是一个额度窗口。
type QuotaWindow struct {
	Window     string    `json:"window"` // 5h week month week_fable
	Label      string    `json:"label,omitempty"`
	Pct        float64   `json:"pct"`
	ResetsAt   time.Time `json:"resets_at,omitempty"`
	ObservedAt time.Time `json:"observed_at,omitempty"` // 官方 CLI 自报的时间；零值表示是估算
	Estimated  bool      `json:"estimated,omitempty"`
}

// QuotaProber 由能主动探测额度的驱动实现（Claude 的 CLI 每次调用都会回报窗口利用率）。
type QuotaProber interface {
	ProbeQuota(ctx context.Context) ([]QuotaWindow, error)
}

// QuotaProberDeep 是更贵的探测：会用到顶配模型，只在手动刷新时调用。
type QuotaProberDeep interface {
	ProbeQuotaDeep(ctx context.Context) ([]QuotaWindow, error)
}

// ErrRateLimited 由驱动返回，表示该渠道被限流或额度用完。
type ErrRateLimited struct {
	Lane       LaneID
	RetryAfter time.Duration
	Detail     string
}

func (e *ErrRateLimited) Error() string { return string(e.Lane) + " 额度暂时用完：" + e.Detail }

// ErrContextTooLong 表示内容太长，所有可用模型都装不下。兼容入口把它转成 context_length_exceeded，
// 宿主据此自己压缩对话再重试：只有宿主知道哪些内容重要，Switchboard 不替它删。
type ErrContextTooLong struct {
	Tokens    int // 估算的输入 token
	MaxWindow int // 可用模型里最大的上下文窗口
}

// Usable 是实际能用的上下文：窗口的九成。
func (e *ErrContextTooLong) Usable() int { return int(float64(e.MaxWindow) * contextHeadroom) }

func (e *ErrContextTooLong) Error() string {
	// 只用窗口的九成（留估算误差和回答的地方），所以按九成说，免得「95 万装不进 100 万」看着自相矛盾
	return fmt.Sprintf("内容太长：约 %d 万 token，可用模型最多放得下约 %d 万；精简或压缩对话后再试", (e.Tokens+5000)/10000, e.Usable()/10000)
}

// ErrProvider 是供应商侧的失败，带一行人话和原始回包。
type ErrProvider struct {
	Summary   string // 界面上显示的一行
	Raw       string // 详情
	Retryable bool   // 换一个候选是否有意义
	// Account 为真表示问题出在这个账号（密钥无效、余额不足），该账号先歇着，请求换下一个候选
	Account  bool
	Cooldown time.Duration
	// Busy 为真表示服务端说现在忙（队列满、上游失败）：请求没被受理，原地等一会再试是安全的，不会重复计费
	Busy bool
}

func (e *ErrProvider) Error() string { return e.Summary }

// Driver 是一条渠道的执行器。订阅渠道一个 CLI 一个驱动；按量付费渠道一个 OpenAI 兼容驱动；媒体渠道一个驱动内部再分供应商。
type Driver interface {
	ID() LaneID
	// Run 执行任务。emit 用于流式事件，可以为 nil。
	Run(ctx context.Context, task *Task, target Target, emit func(Event)) (*Result, error)
	// Health 返回即时状态，不应发起付费请求。
	Health(ctx context.Context) Health
}

// JobStore 由媒体渠道使用，调度器实现。
type JobStore interface {
	Put(job *Job) error
	Get(id string) (*Job, bool)
	List(kind Kind) []*Job
	Update(id string, fn func(*Job)) (*Job, error)
}

// Secrets 是密钥存取，实现放在 keychain。
type Secrets interface {
	Get(name string) (string, error)
	Set(name, value string) error
	Delete(name string) error
}
