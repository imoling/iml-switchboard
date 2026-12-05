package integrations

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imoling/iml-switchboard/internal/config"
)

func claudeEnv(t *testing.T, home string) map[string]string {
	t.Helper()
	b, _ := os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	var d struct {
		Env map[string]string `json:"env"`
	}
	_ = json.Unmarshal(b, &d)
	return d.Env
}

// 老版本接管时只写了三个位置：启动同步把 Fable 和额外一项补上，其它设置不动
func TestSyncClaudeTakeoverFillsNewSlots(t *testing.T) {
	m, home := setup(t)
	path := filepath.Join(home, ".claude", "settings.json")
	_ = os.WriteFile(path, []byte(`{"theme":"dark","env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:18081","ANTHROPIC_DEFAULT_OPUS_MODEL":"router-high","ANTHROPIC_DEFAULT_OPUS_MODEL_NAME":"Switchboard 高档"}}`), 0o600)
	m.SyncClaudeTakeover()
	env := claudeEnv(t, home)
	if env["ANTHROPIC_DEFAULT_FABLE_MODEL"] != "router-smart" || env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] != "router-low" {
		t.Fatalf("应补上新位置：%v", env)
	}
	b, _ := os.ReadFile(path)
	if !strings.Contains(string(b), `"theme": "dark"`) {
		t.Fatalf("其它设置不能动：%s", b)
	}
	// 没接管：不碰文件
	_ = os.WriteFile(path, []byte(`{"env":{}}`), 0o600)
	m.SyncClaudeTakeover()
	if b, _ := os.ReadFile(path); string(b) != `{"env":{}}` {
		t.Fatalf("没接管不该写：%s", b)
	}
}

// 老版本接管时没管 Fable：用户自己设的 Fable 值升级后被启动同步改掉，关接管时要能放回去
func TestUpgradeKeepsUserFableOnDisable(t *testing.T) {
	m, home := setup(t)
	path := filepath.Join(home, ".claude", "settings.json")
	// 老版本接管后的样子：原值文件只记了老键
	_ = os.MkdirAll(filepath.Dir(takeoverSavePath("claude_code")), 0o755)
	_ = os.WriteFile(takeoverSavePath("claude_code"), []byte(`{"ANTHROPIC_MODEL":"opus"}`), 0o600)
	_ = os.WriteFile(path, []byte(`{"env":{"ANTHROPIC_BASE_URL":"http://127.0.0.1:18081","ANTHROPIC_AUTH_TOKEN":"imls-key.claude_code","ANTHROPIC_MODEL":"router-auto",
		"ANTHROPIC_DEFAULT_OPUS_MODEL":"router-high","ANTHROPIC_DEFAULT_OPUS_MODEL_NAME":"Switchboard 高档","NO_PROXY":"127.0.0.1,localhost","ANTHROPIC_DEFAULT_FABLE_MODEL":"my-fable"}}`), 0o600)
	m.SyncClaudeTakeover()
	if env := claudeEnv(t, home); env["ANTHROPIC_DEFAULT_FABLE_MODEL"] != "router-smart" {
		t.Fatalf("升级后应补上 Fable 位置：%v", env)
	}
	m.SyncClaudeTakeover() // 再同步一次，不能把我们写的 router-smart 当原值记下
	if err := m.setClaudeTakeover(false); err != nil {
		t.Fatal(err)
	}
	env := claudeEnv(t, home)
	if env["ANTHROPIC_DEFAULT_FABLE_MODEL"] != "my-fable" || env["ANTHROPIC_MODEL"] != "opus" {
		t.Fatalf("关接管要放回用户原来的值：%v", env)
	}
	// 老版本原值文件里没有的老键，接管前就没有：门面地址、令牌、档位、NO_PROXY 都要撤掉，不然关了接管还指着 Switchboard
	for _, k := range []string{"ANTHROPIC_DEFAULT_FABLE_MODEL_NAME", "ANTHROPIC_BASE_URL", "ANTHROPIC_AUTH_TOKEN", "ANTHROPIC_DEFAULT_OPUS_MODEL", "ANTHROPIC_DEFAULT_OPUS_MODEL_NAME", "NO_PROXY"} {
		if _, ok := env[k]; ok {
			t.Errorf("原本没有的 %s 要删掉：%v", k, env)
		}
	}
	if m.claudeTakenOver() {
		t.Fatal("关掉后不能还指着门面")
	}
}

// Claude Code 菜单的固定位置：默认填档位；换成账号型号后立刻写进 settings.json；账号没了回到默认；关接管时全部撤掉
func TestClaudeSlots(t *testing.T) {
	m, home := setup(t)
	withAccounts(t, m)
	if err := m.setClaudeTakeover(true); err != nil {
		t.Fatal(err)
	}
	env := claudeEnv(t, home)
	for k, want := range map[string]string{
		"ANTHROPIC_DEFAULT_OPUS_MODEL": "router-high", "ANTHROPIC_DEFAULT_SONNET_MODEL": "router-mid", "ANTHROPIC_DEFAULT_HAIKU_MODEL": "router-low",
		"ANTHROPIC_DEFAULT_FABLE_MODEL": "router-smart", "ANTHROPIC_DEFAULT_FABLE_MODEL_NAME": "Switchboard 智能分派",
		"ANTHROPIC_DEFAULT_OPUS_MODEL_NAME": "Switchboard 高档",
	} {
		if env[k] != want {
			t.Errorf("默认 %s = %q，想要 %q", k, env[k], want)
		}
	}
	if _, ok := env["ANTHROPIC_CUSTOM_MODEL_OPTION"]; ok {
		t.Fatalf("额外一项默认不加：%v", env)
	}
	if _, err := m.SetClaudeSlots(map[string]string{"opus": "winwork-snt-5.5", "haiku": "winwork-ds-v4.1-flash", "sonnet": "router-mid", "custom": "gpt-5.5"}); err != nil {
		t.Fatal(err)
	}
	env = claudeEnv(t, home)
	if env["ANTHROPIC_CUSTOM_MODEL_OPTION"] != "gpt-5.5" {
		t.Fatalf("额外一项填了就写：%v", env)
	}
	if _, err := m.SetClaudeSlots(map[string]string{"opus": "winwork-snt-5.5", "haiku": "winwork-ds-v4.1-flash", "custom": ""}); err != nil {
		t.Fatal(err)
	}
	if env = claudeEnv(t, home); env["ANTHROPIC_CUSTOM_MODEL_OPTION"] != "" || env["ANTHROPIC_CUSTOM_MODEL_OPTION_NAME"] != "" {
		t.Fatalf("额外一项改回不加要撤掉：%v", env)
	}
	if env["ANTHROPIC_DEFAULT_OPUS_MODEL"] != "winwork-snt-5.5" || !strings.HasPrefix(env["ANTHROPIC_DEFAULT_OPUS_MODEL_NAME"], "Switchboard · ") {
		t.Fatalf("换成账号型号后要立刻写进去，名字带 Switchboard 前缀：%v", env)
	}
	if env["ANTHROPIC_DEFAULT_HAIKU_MODEL"] != "winwork-ds-v4.1-flash" || env["ANTHROPIC_DEFAULT_SONNET_MODEL"] != "router-mid" {
		t.Fatalf("%v", env)
	}
	if got := m.cfg.Get().Integrations["claude_code"].Slots; len(got) != 2 {
		t.Fatalf("和默认一样的位置不存：%v", got)
	}
	if _, err := m.SetClaudeSlots(map[string]string{"opus": "not-a-model"}); err == nil {
		t.Fatal("账号里没有的型号不能填")
	}
	for _, bad := range []string{"router-sub", "router-top"} {
		if _, err := m.SetClaudeSlots(map[string]string{"opus": bad}); err == nil {
			t.Fatalf("%s 接管后每轮都会失败，不能填", bad)
		}
	}
	if _, err := m.SetClaudeSlots(map[string]string{"opus": ""}); err == nil {
		t.Fatal("固定位置不能留空")
	}
	// 账号停用：存着的型号路由不到了，菜单回到默认
	_ = m.cfg.Update(func(c *config.Config) error {
		c.API[0].Enabled = false
		return nil
	})
	if s := m.claudeSlots().Slots[0]; s.Model != "router-high" {
		t.Fatalf("账号没了应回到默认：%+v", s)
	}
	// 启动同步：settings.json 里还是停用前的型号，要改回默认
	m.SyncClaudeTakeover()
	if env = claudeEnv(t, home); env["ANTHROPIC_DEFAULT_OPUS_MODEL"] != "router-high" {
		t.Fatalf("启动同步应把失效的位置改回默认：%v", env)
	}
	if err := m.setClaudeTakeover(false); err != nil {
		t.Fatal(err)
	}
	env = claudeEnv(t, home)
	for _, k := range []string{"ANTHROPIC_DEFAULT_FABLE_MODEL", "ANTHROPIC_CUSTOM_MODEL_OPTION", "ANTHROPIC_DEFAULT_OPUS_MODEL"} {
		if _, ok := env[k]; ok {
			t.Errorf("关掉接管后 %s 要撤掉", k)
		}
	}
}
