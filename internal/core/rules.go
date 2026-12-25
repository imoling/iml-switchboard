package core

import (
	"regexp"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"

	"github.com/imoling/iml-switchboard/internal/config"
)

// Signals 是从请求里提取的确定性信号，决策顺序里「启发式」那一步也只看它们。
type Signals struct {
	Chars       int  `json:"chars"`
	CodeBlocks  int  `json:"code_blocks"`
	CodeLines   int  `json:"code_lines"`
	HasStack    bool `json:"has_stack"`
	HasImage    bool `json:"has_image"`
	LongInput   bool `json:"long_input"`
	Constraints int  `json:"constraints"`
	Reasoning   bool `json:"reasoning"`
}

var (
	reFence      = regexp.MustCompile("(?s)```.*?```")
	reStack      = regexp.MustCompile(`(?m)(Traceback \(most recent call last\)|^\s+at [\w$.<>]+ \(|Exception in thread|panic: |goroutine \d+ \[|Error: .*\n\s+at |^\s*File ".*", line \d+|\w+Error: |\w+Exception: |segmentation fault|stack trace)`)
	reCodeish    = regexp.MustCompile(`(?m)^\s*(func |def |class |import |#include|const |let |var |public |private |return |if \(|for \(|\}\s*$)`)
	reConstraint = regexp.MustCompile(`(必须|不要|不能|要求|至少|最多|只能|禁止|务必|不得|需要满足|should|must|never|always)`)
	reReasoning  = regexp.MustCompile(`(为什么|证明|推导|原因是什么|权衡|对比分析|利弊|trade-?off|why does|prove)`)
)

// Extract 提取信号。只看文本，不调用任何模型。
func Extract(prompt string, images int, estTokens int) Signals {
	s := Signals{Chars: utf8.RuneCountInString(prompt), HasImage: images > 0}
	fences := reFence.FindAllString(prompt, -1)
	s.CodeBlocks = len(fences)
	for _, f := range fences {
		s.CodeLines += strings.Count(f, "\n") - 1
	}
	if s.CodeBlocks == 0 {
		// 没有围栏但看起来像代码的行数
		if n := len(reCodeish.FindAllString(prompt, -1)); n >= 3 {
			s.CodeBlocks = 1
			s.CodeLines = n
		}
	}
	s.HasStack = reStack.MatchString(prompt)
	s.LongInput = estTokens > 3000 || s.Chars > 6000
	s.Constraints = len(reConstraint.FindAllString(prompt, -1))
	s.Reasoning = reReasoning.MatchString(prompt)
	return s
}

var reSeconds = regexp.MustCompile(`(\d{1,3})\s*(秒|s\b|sec)`)

// ParseSeconds 从提示词里读「N 秒」，没有就返回 0。
func ParseSeconds(prompt string) int {
	m := reSeconds.FindStringSubmatch(strings.ToLower(prompt))
	if len(m) < 2 {
		return 0
	}
	n := 0
	for _, r := range m[1] {
		n = n*10 + int(r-'0')
	}
	return n
}

// EstimateTokens 粗估 token 数：中文按字数除 1.6，其余按字符除 4。
func EstimateTokens(text string) int {
	cjk, other := 0, 0
	for _, r := range text {
		if r >= 0x4e00 && r <= 0x9fff {
			cjk++
		} else {
			other++
		}
	}
	return int(float64(cjk)/1.6) + other/4
}

// MatchTaskType 按 Order 顺序找第一个条件全满足的任务类型。
func MatchTaskType(table []config.TaskType, prompt string, sig Signals) (config.TaskType, bool) {
	rows := append([]config.TaskType(nil), table...)
	sort.SliceStable(rows, func(i, j int) bool { return rows[i].Order < rows[j].Order })
	lower := strings.ToLower(prompt)
	for _, t := range rows {
		if t.Disabled {
			continue
		}
		if matches(t.Match, lower, sig) {
			return t, true
		}
	}
	return config.TaskType{}, false
}

var patternCache sync.Map // 正则字符串 → *regexp.Regexp

func compiled(p string) *regexp.Regexp {
	if v, ok := patternCache.Load(p); ok {
		return v.(*regexp.Regexp)
	}
	re, err := regexp.Compile("(?i)" + p)
	if err != nil {
		re = regexp.MustCompile(`$^`) // 写坏的正则永远不命中，不让一条规则拖垮路由
	}
	patternCache.Store(p, re)
	return re
}

func matches(m config.Match, lower string, sig Signals) bool {
	for _, k := range m.Exclude {
		if strings.Contains(lower, strings.ToLower(k)) {
			return false
		}
	}
	if len(m.Keywords) > 0 || len(m.Patterns) > 0 {
		hit := false
		for _, k := range m.Keywords {
			if strings.Contains(lower, strings.ToLower(k)) {
				hit = true
				break
			}
		}
		for _, p := range m.Patterns {
			if hit {
				break
			}
			if compiled(p).MatchString(lower) {
				hit = true
			}
		}
		if !hit {
			return false
		}
	}
	if m.MaxChars > 0 && sig.Chars > m.MaxChars {
		return false
	}
	if m.MinChars > 0 && sig.Chars < m.MinChars {
		return false
	}
	if m.HasCode != nil && (*m.HasCode != (sig.CodeBlocks > 0)) {
		return false
	}
	if m.HasStack != nil && (*m.HasStack != sig.HasStack) {
		return false
	}
	if m.HasImage != nil && (*m.HasImage != sig.HasImage) {
		return false
	}
	if m.MaxCodeLines > 0 && sig.CodeLines > m.MaxCodeLines {
		return false
	}
	if m.LongInput && !sig.LongInput {
		return false
	}
	return true
}

// Heuristic 是规则表没命中时的兜底打分：返回档位和理由。
func Heuristic(sig Signals) (Tier, string) {
	score := 0
	why := []string{}
	if sig.HasStack {
		score += 3
		why = append(why, "有报错栈")
	}
	if sig.CodeLines > 80 {
		score += 2
		why = append(why, "代码超过 80 行")
	} else if sig.CodeBlocks > 0 {
		score++
		why = append(why, "有代码块")
	}
	if sig.Constraints >= 3 {
		score++
		why = append(why, "约束条件多")
	}
	if sig.Reasoning {
		score++
		why = append(why, "要求推理")
	}
	if sig.Chars > 1500 {
		score++
		why = append(why, "内容长")
	}
	switch {
	case score >= 4:
		return TierHigh, "启发式：" + strings.Join(why, "、")
	case score >= 2:
		return TierMid, "启发式：" + strings.Join(why, "、")
	default:
		if len(why) == 0 {
			why = append(why, "短、无代码、无约束")
		}
		return TierLow, "启发式：" + strings.Join(why, "、")
	}
}

// HeuristicType 给没命中任务表的请求起个看得懂的类型，记录和统计里不再是一句「未归类」：
// 带工具的智能体回合、带代码、长消息、短消息。
func HeuristicType(hasTools bool, sig Signals) string {
	switch {
	case hasTools:
		return "heuristic_tools"
	case sig.CodeBlocks > 0 || sig.HasStack:
		return "heuristic_code"
	case sig.Chars > 1500 || sig.Reasoning || sig.Constraints >= 3:
		return "heuristic_long"
	default:
		return "heuristic_short"
	}
}

// HeuristicNames 是启发式类型在界面上的名字；老记录里的 heuristic 仍叫未归类。
var HeuristicNames = map[string]string{"heuristic": "未归类", "heuristic_tools": "带工具的回合", "heuristic_code": "带代码", "heuristic_long": "长消息", "heuristic_short": "短消息"}

// IsHeuristic 判断是不是启发式兜底出来的类型。
func IsHeuristic(tt string) bool { return strings.HasPrefix(tt, "heuristic") }

// ExplicitHit 是显式指令命中的结果。
type ExplicitHit struct {
	Tier      Tier
	SubOnly   bool
	MediaBest bool
	Word      string
	Prompt    string // 去掉斜杠指令后的提示词
}

// FindExplicit 在提示词里找显式指令。斜杠指令只认开头或独立成词；中文短语认包含。
func FindExplicit(rules []config.Explicit, prompt string) ExplicitHit {
	hit := ExplicitHit{Prompt: prompt}
	lower := strings.ToLower(prompt)
	for _, r := range rules {
		if !r.Enabled {
			continue
		}
		for _, w := range r.Words {
			lw := strings.ToLower(w)
			found := false
			if strings.HasPrefix(lw, "/") {
				for _, tok := range strings.Fields(lower) {
					if tok == lw {
						found = true
						break
					}
				}
				if found {
					hit.Prompt = strings.TrimSpace(strings.ReplaceAll(hit.Prompt, w, ""))
				}
			} else {
				found = strings.Contains(lower, lw)
			}
			if !found {
				continue
			}
			hit.Word = w
			switch {
			case r.Tier != "":
				// 多个命中取最高档
				if tierRank(Tier(r.Tier)) > tierRank(hit.Tier) {
					hit.Tier = Tier(r.Tier)
				}
			case r.Effect == "sub_only":
				hit.SubOnly = true
			case r.Effect == "media_best":
				hit.MediaBest = true
			}
		}
	}
	return hit
}

func tierRank(t Tier) int {
	switch t {
	case TierLow:
		return 1
	case TierMid:
		return 2
	case TierHigh:
		return 3
	case TierTop:
		return 4
	}
	return 0
}

// TierLabel 是档位的标准中文名（不走主题）。
func TierLabel(t Tier) string {
	switch t {
	case TierLow:
		return "低档"
	case TierMid:
		return "中档"
	case TierHigh:
		return "高档"
	case TierTop:
		return "顶配"
	}
	return string(t)
}

// 没闭合的也整段去掉：记录摘录只有 200 字，提醒块常常没到闭合标签就被截断
var reminderRe = regexp.MustCompile(`(?s)<system-reminder\b[^>]*>.*?(?:</system-reminder>|\z)`)

// wrapperRe 是宿主包在用户原话外面的标签（WorkBuddy 的 <session>、<user_query>），只拆标签，留内容
var wrapperRe = regexp.MustCompile(`</?(session|user_query)>`)

// mediaAskLimit 是「直接要图 / 要视频」的长度上限：超过它的多半是宿主塞进来的上下文，不是一句请求。
const mediaAskLimit = 400

// StripInjected 去掉宿主注入的提示块（<system-reminder>…</system-reminder>），只留用户自己说的话。
// 智能体宿主常把技能清单、系统提醒整段塞进用户消息，里面随便一个「动画」「视频」都不该参与路由判断。
func StripInjected(prompt string) string {
	s := wrapperRe.ReplaceAllString(reminderRe.ReplaceAllString(prompt, ""), "")
	// Codex 把附件说明（# Files mentioned by the user）、编辑器上下文放在原话前面，原话跟在这个标题后面
	if i := strings.LastIndex(s, codexRequestMark); i >= 0 {
		s = s[i+len(codexRequestMark):]
	}
	return strings.TrimSpace(s)
}

const codexRequestMark = "## My request for Codex:"

// IsQuoted 判断这段话是不是宿主转述的会话内容（包在 <session> 里）：那是给模型看的上下文，不是一句直接的请求。
func IsQuoted(prompt string) bool {
	return strings.HasPrefix(strings.TrimSpace(reminderRe.ReplaceAllString(prompt, "")), "<session>")
}

// IsMediaAsk 判断这段话像不像一句直接的媒体请求：去掉注入块后不超过 400 字。
func IsMediaAsk(prompt string) bool {
	return len([]rune(StripInjected(prompt))) <= mediaAskLimit
}
