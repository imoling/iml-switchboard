package integrations

// Claude Code 的 /model 菜单不问网关有哪些型号，只认几个固定位置的环境变量：Opus、Sonnet、Haiku、Fable 各一个，
// 再加一项自定义。接管时每个位置填一个型号：默认是路由档位，用户可以在接入页换成账号里的具体型号（ccSwitch 那种用法）。
// 主对话用用户选的那个，子代理默认走 Sonnet 位置，起标题、做摘要走 Haiku 位置。

import (
	"encoding/json"
	"errors"

	"github.com/imoling/iml-switchboard/internal/config"
)

// ClaudeSlot 是菜单里的一个位置。
type ClaudeSlot struct {
	Key     string `json:"key"`     // opus、sonnet、haiku、fable、custom
	Env     string `json:"-"`       // 写进 settings.json 的变量；名字是它加 _NAME
	Label   string `json:"label"`   // 接入页上这个位置叫什么
	Use     string `json:"use"`     // Claude Code 什么时候用这个位置
	Model   string `json:"model"`   // 现在填的型号
	Default string `json:"default"` // 没改时填的
	Name    string `json:"name"`    // 菜单里显示的名字
}

// ClaudeSlotList 是接入页看到的：每个位置和能填的型号。
type ClaudeSlotList struct {
	Slots   []ClaudeSlot `json:"slots"`
	Choices []HostModel  `json:"choices"`
}

var claudeSlotDefs = []ClaudeSlot{
	{Key: "opus", Env: "ANTHROPIC_DEFAULT_OPUS_MODEL", Label: "Opus 位置", Use: "选 Opus 时的主对话", Default: "router-high"},
	{Key: "sonnet", Env: "ANTHROPIC_DEFAULT_SONNET_MODEL", Label: "Sonnet 位置", Use: "选 Sonnet 时的主对话；子代理也用它", Default: "router-mid"},
	{Key: "haiku", Env: "ANTHROPIC_DEFAULT_HAIKU_MODEL", Label: "Haiku 位置", Use: "起标题、做摘要这类后台请求", Default: "router-low"},
	// 顶配只有 Claude 订阅有，接管后的对话都带工具走不了订阅，手选档位又不跨档：填顶配每轮都会失败，所以不给
	{Key: "fable", Env: "ANTHROPIC_DEFAULT_FABLE_MODEL", Label: "Fable 位置", Use: "选 Fable 时的主对话", Default: "router-smart"},
	{Key: "custom", Env: "ANTHROPIC_CUSTOM_MODEL_OPTION", Label: "额外一项", Use: "菜单最下面多出来的一项；不填就没有"},
}

// claudeSlotChoices 是位置能填的型号：路由型号加账号里分进档位或服务报出来的文本型号。
// 订阅优先不能填：接管后的对话都带工具，它接不了
func (m *Manager) claudeSlotChoices() []HostModel {
	var out []HostModel
	for _, c := range m.hostCandidates("claude_code") {
		if c.ID != "router-sub" {
			out = append(out, c)
		}
	}
	return out
}

// ClaudeSlots 返回每个位置现在填的型号。存着的型号没了（账号删了、停用了）就回到默认，菜单里不能出现路由不到的名字
func (m *Manager) claudeSlots() ClaudeSlotList {
	choices := m.claudeSlotChoices()
	names := map[string]string{}
	for _, c := range choices {
		names[c.ID] = c.Name
		if c.Group != "Switchboard" {
			names[c.ID] = "Switchboard · " + c.Name // 和 WorkBuddy 菜单一样带前缀，用户才知道走的是谁
		}
	}
	saved := m.cfg.Get().Integrations["claude_code"].Slots
	out := ClaudeSlotList{Choices: choices}
	for _, s := range claudeSlotDefs {
		s.Model = s.Default
		if v := saved[s.Key]; v != "" && names[v] != "" {
			s.Model = v
		}
		s.Name = names[s.Model]
		out.Slots = append(out.Slots, s)
	}
	return out
}

// SyncClaudeTakeover 启动时把接管写进 settings.json 的 env 对齐到现在的样子：老版本接管时只写了三个位置，
// 账号停用后位置里的型号也该回到默认。没接管不动；已经一致就不写文件
func (m *Manager) SyncClaudeTakeover() {
	m.claudeMu.Lock()
	defer m.claudeMu.Unlock()
	if !m.claudeTakenOver() {
		return
	}
	_, env, err := readSettingsEnv(m.claudeSettingsPath())
	if err != nil {
		return
	}
	for _, s := range m.claudeSlots().Slots {
		var cur, name string
		_ = json.Unmarshal(env[s.Env], &cur)
		_ = json.Unmarshal(env[s.Env+"_NAME"], &name)
		if cur != s.Model || name != s.Name {
			_ = m.writeClaudeTakeover(true)
			return
		}
	}
}

// ClaudeSlots 给接入页用
func (m *Manager) ClaudeSlots() (any, error) { return m.claudeSlots(), nil }

// SetClaudeSlots 保存位置填的型号；空串或和默认一样表示用默认。已接管就立刻重写 settings.json，Claude Code 新开会话生效
func (m *Manager) SetClaudeSlots(in map[string]string) (any, error) {
	valid := map[string]bool{}
	for _, c := range m.claudeSlotChoices() {
		valid[c.ID] = true
	}
	keep := map[string]string{}
	for _, s := range claudeSlotDefs {
		v, ok := in[s.Key]
		if !ok || v == s.Default {
			continue
		}
		if v == "router-sub" {
			return nil, errors.New(s.Label + "不能填订阅优先：接管后的对话都带工具，订阅接不了")
		}
		if !valid[v] {
			return nil, errors.New(s.Label + "填的型号不在账号里：" + v)
		}
		keep[s.Key] = v
	}
	if len(keep) == 0 {
		keep = nil
	}
	if err := m.cfg.Update(func(c *config.Config) error {
		it := c.Integrations["claude_code"]
		it.Slots = keep
		c.Integrations["claude_code"] = it
		return nil
	}); err != nil {
		return nil, err
	}
	m.claudeMu.Lock()
	defer m.claudeMu.Unlock()
	if m.claudeTakenOver() { // 加锁后再看：刚被关掉接管的不能又写回去
		if err := m.writeClaudeTakeover(true); err != nil {
			return m.claudeSlots(), err
		}
	}
	return m.claudeSlots(), nil
}
