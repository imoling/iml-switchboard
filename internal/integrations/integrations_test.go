package integrations

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/imoling/iml-switchboard/internal/config"
	"github.com/imoling/iml-switchboard/internal/core"
)

func setup(t *testing.T) (*Manager, string) {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home) // Windows 上主目录看的是它
	t.Setenv("IMLS_DATA_DIR", filepath.Join(home, "data"))
	cs, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	_ = os.MkdirAll(filepath.Join(home, ".claude"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".claude", "settings.json"), []byte(`{"model":"fable","theme":"dark"}`), 0o644)
	_ = os.WriteFile(filepath.Join(home, ".claude", "CLAUDE.md"), []byte("# 我的规则\n\n- 中文交流\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".hermes"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".hermes", "config.yaml"), []byte("_config_version: 33\n# 这是注释，不能丢\nplatforms:\n  homeassistant:\n    enabled: false\n"), 0o644)
	_ = os.MkdirAll(filepath.Join(home, ".workbuddy"), 0o755)
	_ = os.WriteFile(filepath.Join(home, ".workbuddy", "models.json"), []byte(`[{"id":"deepseek-v4-pro","name":"DeepSeek","vendor":"DeepSeek","url":"https://api.deepseek.com/chat/completions","apiKey":"x","supportsToolCall":true}]`), 0o644)
	m := New(cs, "/usr/local/bin/imls", "http://127.0.0.1:18081", func() string { return "imls-key" })
	reg := core.NewRegistry(1.0 / 7.1)
	m.ModelName, m.Lookup = reg.Display, reg.Lookup
	m.codexBundled = func() ([]byte, error) { return []byte(fakeCodexCatalog), nil }
	m.codexCheck = func(string) error { return nil }
	m.codexStamp = func() string { return "codex 1" }
	return m, home
}

// fakeCodexCatalog 仿 Codex 自带的目录：第一行开了代码模式，不能当模板。
const fakeCodexCatalog = `{"models":[
{"slug":"gpt-5.6-sol","visibility":"list","tool_mode":"code_mode_only","use_responses_lite":true,"multi_agent_version":"v2","apply_patch_tool_type":"freeform","supports_search_tool":true,"context_window":272000,"max_context_window":272000},
{"slug":"gpt-5.5","visibility":"list","use_responses_lite":false,"apply_patch_tool_type":"freeform","supports_search_tool":true,"service_tiers":[{"id":"priority"}],"additional_speed_tiers":["fast"],"context_window":272000,"max_context_window":272000,"base_instructions":"模板提示词"},
{"slug":"codex-auto-review","visibility":"hide","use_responses_lite":false,"apply_patch_tool_type":"freeform","supports_search_tool":true}]}`

func TestClaudeMdAndCommandsAndOpusplan(t *testing.T) {
	m, home := setup(t)
	if err := m.setClaudeMd(true); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
	if !strings.HasPrefix(string(b), "# 我的规则") || strings.Count(string(b), markStart) != 1 || !strings.Contains(string(b), "generate_image") {
		t.Fatalf("块应追加在末尾且只有一份：\n%s", b)
	}
	_ = m.setClaudeMd(true) // 幂等
	b, _ = os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
	if strings.Count(string(b), markStart) != 1 {
		t.Fatal("重复写入应只保留一份")
	}
	_ = m.setClaudeMd(false)
	b, _ = os.ReadFile(filepath.Join(home, ".claude", "CLAUDE.md"))
	if strings.Contains(string(b), markStart) || !strings.Contains(string(b), "中文交流") {
		t.Fatalf("移除后应只剩原内容：\n%s", b)
	}
	if err := m.setCommands(true); err != nil || !m.commandsInstalled() {
		t.Fatal(err)
	}
	_ = m.setCommands(false)
	if m.commandsInstalled() {
		t.Fatal("命令应被移除")
	}
	if err := m.setOpusplan(true); err != nil || !m.claudeModelIs("opusplan") {
		t.Fatal(err)
	}
	_ = m.setOpusplan(false)
	if !m.claudeModelIs("fable") {
		t.Fatal("关闭后应恢复 fable")
	}
	b, _ = os.ReadFile(filepath.Join(home, ".claude", "settings.json"))
	if !strings.Contains(string(b), `"theme": "dark"`) {
		t.Fatalf("其它设置不能丢：%s", b)
	}
}

func TestHermes(t *testing.T) {
	m, home := setup(t)
	if _, err := m.Connect("hermes", nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".hermes", "config.yaml"))
	s := string(b)
	for _, want := range []string{"# 这是注释，不能丢", "mcp_servers:", "iml-switchboard:", "command: /usr/local/bin/imls", "IMLS_HOST: hermes", "image_gen:", "base_url: http://127.0.0.1:18081/v1", "api_key: imls-key", "_config_version: 33"} {
		if !strings.Contains(s, want) {
			t.Fatalf("缺少 %q：\n%s", want, s)
		}
	}
	if m.view("hermes")["status"] != "connected" {
		t.Fatal("应为 connected")
	}
	backups, _ := filepath.Glob(filepath.Join(home, ".hermes", "config.yaml.bak-imls-*"))
	if len(backups) != 1 {
		t.Fatal("应有一份备份")
	}
	if _, err := m.Disconnect("hermes"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(home, ".hermes", "config.yaml"))
	if strings.Contains(string(b), "iml-switchboard") || strings.Contains(string(b), "image_gen") || !strings.Contains(string(b), "homeassistant") {
		t.Fatalf("断开后应干净：\n%s", b)
	}
}

func TestWorkBuddy(t *testing.T) {
	m, home := setup(t)
	if _, err := m.Connect("workbuddy", nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(home, ".workbuddy", "models.json"))
	s := string(b)
	// 没有按量付费账号时写进去的是六个路由型号：自动分档、智能分派、三个档位、订阅优先
	if !strings.Contains(s, `"router-auto"`) || !strings.Contains(s, `"router-smart"`) || !strings.Contains(s, `"router-sub"`) || !strings.Contains(s, `"deepseek-v4-pro"`) || strings.Count(s, `"apiKey": "imls-key"`) != 6 {
		t.Fatalf("%s", s)
	}
	_, _ = m.Connect("workbuddy", nil) // 幂等
	b, _ = os.ReadFile(filepath.Join(home, ".workbuddy", "models.json"))
	if strings.Count(string(b), `"router-auto"`) != 1 {
		t.Fatal("重复接入不应重复添加")
	}
	_, _ = m.Disconnect("workbuddy")
	b, _ = os.ReadFile(filepath.Join(home, ".workbuddy", "models.json"))
	if strings.Contains(string(b), "router-") || !strings.Contains(string(b), "deepseek-v4-pro") {
		t.Fatalf("%s", b)
	}
	if !strings.Contains(m.workbuddySnippet(), "router-auto") {
		t.Fatal("片段应包含模型")
	}
}

// 用户在接入页把 router-auto 去掉了：写进去的条目照样能用，接入页也得显示已接入
func TestWorkBuddyConnectedWithoutRouterAuto(t *testing.T) {
	m, home := setup(t)
	path := filepath.Join(home, ".workbuddy", "models.json")
	_ = os.WriteFile(path, []byte(`[{"id":"deepseek-v4-pro","vendor":"DeepSeek"},{"id":"gpt-6-astra","name":"Switchboard · gpt-6-astra","vendor":"Switchboard"}]`), 0o644)
	if !m.workbuddyHas() {
		t.Fatal("模型表里有 Switchboard 写的条目，应算已接入")
	}
	_ = os.WriteFile(path, []byte(`[{"id":"deepseek-v4-pro","vendor":"DeepSeek"}]`), 0o644)
	if m.workbuddyHas() {
		t.Fatal("没有我们的条目，不算已接入")
	}
}

// WinWork 内嵌的 Claude Code 用自己的配置目录；登记 MCP 时其它字段要原样保留，宿主名记为 winwork
func TestWinWork(t *testing.T) {
	m, home := setup(t)
	if m.view("winwork")["available"] != false {
		t.Fatal("没有配置目录时应显示未安装")
	}
	dir := filepath.Join(home, ".kooky-data", "claude-config")
	_ = os.MkdirAll(dir, 0o755)
	orig := `{"numStartups": 12, "machineID": "abc", "mcpServers": {"playwright-test": {"type": "stdio", "command": "npx", "args": ["playwright"]}}, "projects": {"/x": {"allowedTools": []}}, "theme": "dark"}`
	_ = os.WriteFile(filepath.Join(dir, ".claude.json"), []byte(orig), 0o600)
	if m.view("winwork")["status"] != "disconnected" {
		t.Fatalf("有目录但没登记应是未接入：%v", m.view("winwork"))
	}
	if _, err := m.Connect("winwork", nil); err != nil {
		t.Fatal(err)
	}
	b, _ := os.ReadFile(filepath.Join(dir, ".claude.json"))
	var top map[string]any
	if err := json.Unmarshal(b, &top); err != nil {
		t.Fatal(err)
	}
	servers := top["mcpServers"].(map[string]any)
	ours, ok := servers[mcpName].(map[string]any)
	if !ok || ours["command"] != "/usr/local/bin/imls" || ours["env"].(map[string]any)["IMLS_HOST"] != "winwork" {
		t.Fatalf("登记内容不对：%v", servers)
	}
	if _, ok := servers["playwright-test"]; !ok || top["numStartups"] != float64(12) || top["theme"] != "dark" || top["machineID"] != "abc" {
		t.Fatalf("其它字段不能丢：%s", b)
	}
	if _, err := os.Stat(filepath.Join(dir, ".claude.json.bak-switchboard")); err != nil {
		t.Fatal("动之前要留备份")
	}
	md, _ := os.ReadFile(filepath.Join(dir, "CLAUDE.md"))
	if !strings.Contains(string(md), "generate_image") || !commandsInstalledIn(dir) {
		t.Fatal("调用约定和斜杠命令要写进 WinWork 的配置目录")
	}
	if v := m.view("winwork"); v["status"] != "connected" {
		t.Fatalf("%v", v)
	}
	if _, err := m.Disconnect("winwork"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(dir, ".claude.json"))
	if strings.Contains(string(b), mcpName) || !strings.Contains(string(b), "playwright-test") || commandsInstalledIn(dir) {
		t.Fatalf("断开后应只去掉我们的条目：%s", b)
	}
}

// 装了 WinWork：它的型号单列进 WorkBuddy 的模型表；重复接入不会重复写
func TestWorkBuddyWinWorkEntries(t *testing.T) {
	m, home := setup(t)
	_ = m.cfg.Update(func(c *config.Config) error {
		c.API = append(c.API, config.APIAccount{ID: "winwork", Provider: "winwork", Enabled: true, Models: map[string][]string{"high": {"winwork-snt-5.5"}, "low": {"winwork-ds-v4.1-flash"}}})
		return nil
	})
	for i := 0; i < 2; i++ {
		if _, err := m.Connect("workbuddy", nil); err != nil {
			t.Fatal(err)
		}
	}
	b, _ := os.ReadFile(filepath.Join(home, ".workbuddy", "models.json"))
	s := string(b)
	if strings.Count(s, `"winwork-snt-5.5"`) != 1 || strings.Count(s, `"router-auto"`) != 1 || !strings.Contains(s, "WinWork Sonnet 5.5") || !strings.Contains(s, `"deepseek-v4-pro"`) {
		t.Fatalf("WinWork 型号应各写一次，原有条目保留：%s", s)
	}
	if _, err := m.Disconnect("workbuddy"); err != nil {
		t.Fatal(err)
	}
	b, _ = os.ReadFile(filepath.Join(home, ".workbuddy", "models.json"))
	if strings.Contains(string(b), "winwork-") || !strings.Contains(string(b), `"deepseek-v4-pro"`) {
		t.Fatalf("断开应去掉我们的全部条目：%s", b)
	}
}

// Hermes 的接管：主模型改指到 Switchboard，关掉原样放回；别的段不动
func TestHermesTakeover(t *testing.T) {
	m, home := setup(t)
	cfg := filepath.Join(home, ".hermes", "config.yaml")
	b, _ := os.ReadFile(cfg)
	_ = os.WriteFile(cfg, append([]byte("model:\n  default: anthropic/claude-opus-4\n  provider: openrouter\n"), b...), 0o600)
	if m.view("hermes")["options"].(map[string]bool)["takeover"] {
		t.Fatal("接管前不该是开的")
	}
	if _, err := m.Update("hermes", map[string]bool{"takeover": true}); err != nil {
		t.Fatal(err)
	}
	s, _ := os.ReadFile(cfg)
	for _, want := range []string{"provider: custom", "base_url: http://127.0.0.1:18081/v1", "default: router-auto", "api_key: imls-key", "homeassistant"} {
		if !strings.Contains(string(s), want) {
			t.Fatalf("缺少 %q：\n%s", want, s)
		}
	}
	if !m.view("hermes")["options"].(map[string]bool)["takeover"] {
		t.Fatal("接管后应是开的")
	}
	if _, err := m.Update("hermes", map[string]bool{"takeover": false}); err != nil {
		t.Fatal(err)
	}
	s, _ = os.ReadFile(cfg)
	if !strings.Contains(string(s), "provider: openrouter") || !strings.Contains(string(s), "default: anthropic/claude-opus-4") || strings.Contains(string(s), "router-auto") {
		t.Fatalf("关掉后应放回原来的 model 段：\n%s", s)
	}
}

// 只装了 DeepSeek Harness 桌面版、dsh 还没进 PATH：数据目录里有它自己建的 profiles 就算装了
func TestDshDetectedByDataDir(t *testing.T) {
	m, home := setup(t)
	t.Setenv("PATH", t.TempDir())
	t.Setenv("DSH_HOME", filepath.Join(home, ".dsh"))
	if m.view("deepseek_harness")["available"] != false {
		t.Fatal("什么都没有时应算没装")
	}
	_ = os.MkdirAll(filepath.Join(home, ".dsh", "profiles"), 0o755)
	if m.view("deepseek_harness")["available"] != true {
		t.Fatal("有 profiles 目录就该算装了")
	}
}

func TestCustomIntegrationAndAntigravity(t *testing.T) {
	home := t.TempDir()
	t.Setenv("IMLS_DATA_DIR", filepath.Join(home, "data"))
	cs, err := config.Open()
	if err != nil {
		t.Fatal(err)
	}
	m := New(cs, "/usr/local/bin/imls", "http://127.0.0.1:18081", func() string { return "imls-secret" })
	m.home = home

	// Antigravity 内置视图：未建目录时不可用，建目录后支持一键接入、自动同步与断开
	ag := m.view("antigravity")
	if ag["available"] != false || !strings.Contains(ag["snippet"].(string), "IMLS_HOST") {
		t.Fatalf("antigravity 视图不对：%v", ag)
	}
	_ = os.MkdirAll(filepath.Join(home, ".gemini", "antigravity"), 0o755)
	if m.view("antigravity")["available"] != true {
		t.Fatal("存在 .gemini/antigravity 目录应视为已安装")
	}
	if _, err := m.Connect("antigravity", nil); err != nil {
		t.Fatalf("接入 antigravity 失败：%v", err)
	}
	if m.view("antigravity")["status"] != "connected" {
		t.Fatalf("接入后应为 connected：%v", m.view("antigravity"))
	}
	// 模拟旧路径，SyncAntigravity 自动更新为当前 exe
	m.exe = "/Applications/Switchboard.app/Contents/MacOS/imls"
	m.SyncAntigravity()
	b, _ := os.ReadFile(m.antigravityMcpCfg())
	if !strings.Contains(string(b), m.exe) || !strings.Contains(string(b), `"IMLS_HOST": "antigravity"`) {
		t.Fatalf("SyncAntigravity 未同步更新：%s", string(b))
	}
	if _, err := m.Disconnect("antigravity"); err != nil {
		t.Fatalf("断开 antigravity 失败：%v", err)
	}
	if m.view("antigravity")["status"] != "disconnected" {
		t.Fatalf("断开后应为 disconnected：%v", m.view("antigravity"))
	}

	// 添加、停用、删除自定义应用
	added, err := m.AddCustom("Cursor IDE")
	if err != nil {
		t.Fatal(err)
	}
	id, _ := added["id"].(string)
	if id != "cursor_ide" || added["custom"] != true || !strings.Contains(added["snippet"].(string), "IMLS_HOST=cursor_ide") {
		t.Fatalf("自定义应用视图不对：%v", added)
	}
	upd, err := m.Update(id, map[string]bool{"disabled": true})
	if err != nil || upd["disabled"] != true || upd["status"] != "disconnected" {
		t.Fatalf("停用自定义应用不对：%v %v", upd, err)
	}
	if err := m.DeleteCustom("claude_code"); err == nil {
		t.Fatal("内置应用不应允许删除")
	}
	if err := m.DeleteCustom(id); err != nil {
		t.Fatalf("删除自定义应用失败：%v", err)
	}
}
