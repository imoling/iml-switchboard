package integrations

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

// hermesProfile 在假 HOME 里建一个 profile，内容仿真机上的：自己的提供商、MCP 和 enabled_toolsets 白名单。
func hermesProfile(t *testing.T, home string) string {
	t.Helper()
	dir := filepath.Join(home, ".hermes", "profiles", "work")
	_ = os.MkdirAll(dir, 0o755)
	p := filepath.Join(dir, "config.yaml")
	_ = os.WriteFile(p, []byte(`model:
  default: deepseek-v4-flash
  provider: deepseek-v4-flash
# 用户的注释
custom_providers:
  - name: deepseek-v4-flash
    base_url: https://api.deepseek.com/v1
    api_mode: openai
mcp_servers:
  baidu-maps:
    url: https://example.com/mcp
enabled_toolsets:
  - hermes-cli
  - baidu-maps
`), 0o600)
	return p
}

func readYAML(t *testing.T, p string) map[string]any {
	t.Helper()
	b, err := os.ReadFile(p)
	if err != nil {
		t.Fatal(err)
	}
	var v map[string]any
	if err := yaml.Unmarshal(b, &v); err != nil {
		t.Fatalf("写坏了：%v\n%s", err, b)
	}
	return v
}

func dig(v any, keys ...string) any {
	for _, k := range keys {
		m, ok := v.(map[string]any)
		if !ok {
			return nil
		}
		v = m[k]
	}
	return v
}

// 接入后 Switchboard 是 Hermes 的一个提供商，默认配置和每个 profile 都写；断开后干净
func TestHermesProvider(t *testing.T) {
	m, home := setup(t)
	root := filepath.Join(home, ".hermes", "config.yaml")
	prof := hermesProfile(t, home)
	if _, err := m.Connect("hermes", nil); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, prof} {
		c := readYAML(t, p)
		pv := dig(c, "providers", "iml-switchboard")
		if dig(pv, "base_url") != "http://127.0.0.1:18081/v1" || dig(pv, "api_key") != "imls-key.hermes" || dig(pv, "transport") != "chat_completions" {
			t.Fatalf("%s 的提供商不对：%v", p, pv)
		}
		if dig(pv, "default_model") != "router-auto" || dig(pv, "models", "router-auto") == nil {
			t.Fatalf("%s 的型号表不对：%v", p, dig(pv, "models"))
		}
		if dig(c, "mcp_servers", "iml-switchboard", "command") != "/usr/local/bin/imls" || dig(c, "mcp_servers", "iml-switchboard", "env", "IMLS_HOST") != "hermes" {
			t.Fatalf("%s 缺派活工具", p)
		}
		// 生图引用提供商拿密钥：Hermes 0.23 起不读 image_gen.openai.api_key
		if dig(c, "image_gen", "openai", "provider") != "iml-switchboard" || dig(c, "image_gen", "openai", "api_key") != nil || dig(c, "image_gen", "openai", "base_url") != nil {
			t.Fatalf("%s 的生图不对：%v", p, dig(c, "image_gen"))
		}
	}
	b, _ := os.ReadFile(root)
	if !strings.Contains(string(b), "# 这是注释，不能丢") {
		t.Fatalf("注释丢了：\n%s", b)
	}
	c := readYAML(t, prof)
	if dig(c, "model", "provider") != "deepseek-v4-flash" {
		t.Fatal("接入不该碰主模型")
	}
	if ts := c["enabled_toolsets"].([]any); len(ts) != 3 || ts[2] != "iml-switchboard" {
		t.Fatalf("profile 有工具白名单时要把派活工具补进去：%v", ts)
	}
	if _, ok := readYAML(t, root)["enabled_toolsets"]; ok {
		t.Fatal("没有白名单的配置不该新加一个，否则别的工具会被关掉")
	}
	if m.view("hermes")["status"] != "connected" {
		t.Fatal("应为已接入")
	}

	if _, err := m.Disconnect("hermes"); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, prof} {
		b, _ := os.ReadFile(p)
		if strings.Contains(string(b), "iml-switchboard") || strings.Contains(string(b), "image_gen") {
			t.Fatalf("断开后应干净：\n%s", b)
		}
	}
	c = readYAML(t, prof)
	if dig(c, "mcp_servers", "baidu-maps") == nil || len(c["enabled_toolsets"].([]any)) != 2 || dig(c, "model", "provider") != "deepseek-v4-flash" {
		t.Fatalf("断开不该动用户自己的东西：%v", c)
	}
	if m.view("hermes")["status"] == "connected" {
		t.Fatal("断开后不该是已接入")
	}
}

// 接管只把主模型指到提供商，每份配置各存各的原值，关掉放回
func TestHermesTakeoverProvider(t *testing.T) {
	m, home := setup(t)
	root := filepath.Join(home, ".hermes", "config.yaml")
	b, _ := os.ReadFile(root)
	_ = os.WriteFile(root, append([]byte("model:\n  default: anthropic/claude-opus-4\n  provider: openrouter\n"), b...), 0o600)
	prof := hermesProfile(t, home)
	if m.view("hermes")["options"].(map[string]bool)["takeover"] {
		t.Fatal("接管前不该是开的")
	}
	if _, err := m.Update("hermes", map[string]bool{"takeover": true}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{root, prof} {
		c := readYAML(t, p)
		if dig(c, "model", "provider") != "iml-switchboard" || dig(c, "model", "default") != "router-auto" || dig(c, "model", "base_url") != nil || dig(c, "model", "api_key") != nil {
			t.Fatalf("%s 的主模型不对：%v", p, c["model"])
		}
		if dig(c, "providers", "iml-switchboard") == nil {
			t.Fatalf("%s 接管时提供商要一起写上", p)
		}
	}
	if !m.view("hermes")["options"].(map[string]bool)["takeover"] {
		t.Fatal("接管后应是开的")
	}
	if got := m.OriginalModel("hermes"); got != "anthropic/claude-opus-4" {
		t.Fatalf("原价要按接管前的型号算，得到 %q", got)
	}
	// 再开一次不能把存档盖成 Switchboard 自己
	if _, err := m.Update("hermes", map[string]bool{"takeover": true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update("hermes", map[string]bool{"takeover": false}); err != nil {
		t.Fatal(err)
	}
	if c := readYAML(t, root); dig(c, "model", "provider") != "openrouter" || dig(c, "model", "default") != "anthropic/claude-opus-4" {
		t.Fatalf("默认配置关掉后应放回：%v", c["model"])
	}
	if c := readYAML(t, prof); dig(c, "model", "provider") != "deepseek-v4-flash" || dig(c, "model", "default") != "deepseek-v4-flash" {
		t.Fatalf("profile 关掉后应放回：%v", c["model"])
	}
	if m.view("hermes")["options"].(map[string]bool)["takeover"] {
		t.Fatal("关掉后不该是开的")
	}
	// 关掉接管不等于断开：提供商还在
	if dig(readYAML(t, prof), "providers", "iml-switchboard") == nil {
		t.Fatal("关掉接管后提供商应保留")
	}
}

// 老版本写的配置（生图带 api_key、接管写 provider: custom）再接一次就换成新写法
func TestHermesUpgradeOldConfig(t *testing.T) {
	m, home := setup(t)
	root := filepath.Join(home, ".hermes", "config.yaml")
	_ = os.WriteFile(root, []byte(`model:
  default: router-auto
  provider: custom
  base_url: http://127.0.0.1:18081/v1
  api_key: imls-key
mcp_servers:
  iml-switchboard:
    command: /old/imls
    args: [mcp]
image_gen:
  provider: openai
  openai:
    base_url: http://127.0.0.1:18081/v1
    api_key: imls-key
`), 0o600)
	if !m.view("hermes")["options"].(map[string]bool)["takeover"] {
		t.Fatal("老写法的接管也要认出来")
	}
	if _, err := m.Connect("hermes", nil); err != nil {
		t.Fatal(err)
	}
	c := readYAML(t, root)
	if dig(c, "image_gen", "openai", "base_url") != nil || dig(c, "image_gen", "openai", "provider") != "iml-switchboard" {
		t.Fatalf("生图应改成引用提供商：%v", c["image_gen"])
	}
	if dig(c, "mcp_servers", "iml-switchboard", "command") != "/usr/local/bin/imls" {
		t.Fatal("派活工具的路径应更新")
	}
	// 老接管没有存档：关掉时至少不再指着 Switchboard
	if _, err := m.Update("hermes", map[string]bool{"takeover": false}); err != nil {
		t.Fatal(err)
	}
	if dig(readYAML(t, root), "model") != nil {
		t.Fatal("没存档的老接管关掉后应删掉 model 段")
	}
}

// 型号表改了要立刻写进已接入的 Hermes
func TestHermesModelList(t *testing.T) {
	m, home := setup(t)
	prof := hermesProfile(t, home)
	if _, err := m.Connect("hermes", nil); err != nil {
		t.Fatal(err)
	}
	if _, err := m.SetHostModels("hermes", []string{"router-mid", "router-auto"}); err != nil {
		t.Fatal(err)
	}
	pv := dig(readYAML(t, prof), "providers", "iml-switchboard")
	models, _ := dig(pv, "models").(map[string]any)
	if len(models) != 2 || models["router-mid"] == nil || dig(pv, "default_model") != "router-mid" {
		t.Fatalf("型号表没跟上：%v", pv)
	}
}

func TestHermesMissing(t *testing.T) {
	m, home := setup(t)
	_ = os.RemoveAll(filepath.Join(home, ".hermes"))
	if m.view("hermes")["available"] != false {
		t.Fatal("没装 Hermes 应不可用")
	}
	if _, err := m.Connect("hermes", nil); err == nil {
		t.Fatal("没装 Hermes 接入应报错")
	}
	if _, err := m.Disconnect("hermes"); err != nil {
		t.Fatalf("没装 Hermes 断开不该报错：%v", err)
	}
}
