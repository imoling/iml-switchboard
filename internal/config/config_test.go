package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"
)

// 老配置（没有 rules_version）升级：没改过的内置行换新规则，改过档位的保留档位，新类型补进来，删掉的旧行不复活。
func TestMergeRulesUpgradesOldConfig(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IMLS_DATA_DIR", dir)
	old := Default()
	old.Routing.RulesVersion = 0
	var table []TaskType
	for _, r := range old.Routing.TaskTable {
		switch r.Type {
		case "hard_problem", "code_write", "tech_issue", "explain":
			continue // 旧版没有这几行
		case "summarize":
			continue // 用户删掉了
		case "image":
			r.Match.Exclude = nil
		case "review":
			r.Tier = "high" // 用户改过档位
			r.Match.Exclude = nil
		case "rewrite":
			r.Hint = "我的说明" // 用户改过识别说明
			r.Match = Match{Keywords: []string{"我的说明"}}
		}
		table = append(table, r)
	}
	old.Routing.TaskTable = table
	b, _ := yaml.Marshal(old)
	s := strings.Replace(string(b), "rules_version: 0\n", "", 1)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]TaskType{}
	for _, r := range st.Get().Routing.TaskTable {
		got[r.Type] = r
	}
	for _, typ := range []string{"hard_problem", "code_write", "tech_issue", "explain"} {
		if _, ok := got[typ]; !ok {
			t.Errorf("新类型 %s 没补进来", typ)
		}
	}
	if _, ok := got["summarize"]; ok {
		t.Error("用户删掉的行不该复活")
	}
	if len(got["image"].Match.Exclude) == 0 {
		t.Error("没改过的内置行应换成带排除词的新规则")
	}
	if got["review"].Tier != "high" {
		t.Errorf("用户改的档位被覆盖了：%s", got["review"].Tier)
	}
	if kw := got["rewrite"].Match.Keywords; len(kw) != 1 || kw[0] != "我的说明" {
		t.Errorf("用户改过的识别说明被覆盖了：%v", kw)
	}
	if st.Get().Routing.RulesVersion != RulesVersion {
		t.Errorf("版本号没更新：%d", st.Get().Routing.RulesVersion)
	}
	// 合并已落盘：删掉一个新行后重开，不该再补回来
	_ = st.Update(func(c *Config) error {
		var keep []TaskType
		for _, r := range c.Routing.TaskTable {
			if r.Type != "explain" {
				keep = append(keep, r)
			}
		}
		c.Routing.TaskTable = keep
		return nil
	})
	st2, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st2.Get().Routing.TaskTable {
		if r.Type == "explain" {
			t.Error("升级后删掉的新行，重开又补回来了")
		}
	}
}

func TestMoney(t *testing.T) {
	usd := Settings{USDPerCNY: 1.0 / 7.1}
	cny := Settings{USDPerCNY: 1.0 / 7.1, Currency: "CNY"}
	for _, c := range []struct {
		st   Settings
		in   float64
		want string
	}{
		{usd, 30, "$30.00"}, {usd, 0, "$0"}, {usd, 0.0015, "$0.0015"}, {usd, 1.5, "$1.50"},
		{cny, 30, "¥213.00"}, {cny, 0, "¥0"}, {cny, 0.0003, "¥0.0021"}, {cny, 1.5, "¥10.65"},
	} {
		if got := c.st.Money(c.in); got != c.want {
			t.Errorf("%s %v → %s，想要 %s", c.st.Currency, c.in, got, c.want)
		}
	}
	// 人民币账号：显示人民币时用账单原价，显示美元时用美元
	if got := cny.MoneyNative(0.1, 0.72, "CNY"); got != "¥0.72" {
		t.Errorf("got %s", got)
	}
	if got := usd.MoneyNative(0.1, 0.72, "CNY"); got != "$0.10" {
		t.Errorf("got %s", got)
	}
}

func TestCheckHostKey(t *testing.T) {
	for _, c := range []struct {
		got, host string
		ok        bool
	}{
		{"imls-k", "", true}, {"imls-k.pi", "pi", true}, {"imls-k.deepseek_harness", "deepseek_harness", true},
		{"imls-k.", "", false}, {"imls-kx", "", false}, {"x.imls-k.pi", "", false}, {"imls-k.Pi", "", false}, {"imls-k.a/b", "", false}, {"", "", false},
	} {
		host, ok := CheckHostKey(c.got, "imls-k")
		if host != c.host || ok != c.ok {
			t.Errorf("%q → %q %v，想要 %q %v", c.got, host, ok, c.host, c.ok)
		}
	}
	if _, ok := CheckHostKey("anything", ""); ok {
		t.Error("没设密钥时一律拒绝")
	}
}

// 4 之前新建的行排在 100 以后、落在「短问答」后面，短句永远轮不到：升级时挪到最前
func TestMergeRulesMovesCustomRowsFirst(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IMLS_DATA_DIR", dir)
	old := Default()
	old.Routing.RulesVersion = 3
	old.Routing.TaskTable = append(old.Routing.TaskTable, TaskType{Type: "拼豆", Name: "拼豆", Hint: "拼豆", Tier: "low", Order: 105, Match: Match{Keywords: []string{"拼豆"}}})
	b, _ := yaml.Marshal(old)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	first := st.Get().Routing.TaskTable[0]
	if first.Type != "拼豆" || first.Order != CustomOrder {
		t.Fatalf("自定义行应挪到最前：%s order=%d", first.Type, first.Order)
	}
}

// 7 去掉了「动画」：老配置里这一行升级时摘掉，对话里提到动画不再转去渲染动效视频
func TestMergeRulesDropsAnimationRow(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IMLS_DATA_DIR", dir)
	old := Default()
	old.Routing.RulesVersion = 6
	old.Routing.TaskTable = append(old.Routing.TaskTable, TaskType{Type: "animation", Name: "动画", Hint: "调用 make_animation，或「动画」「动效」「Remotion」", Kind: "animation", Order: 3, Match: Match{Keywords: []string{"动画", "动效"}}})
	b, _ := yaml.Marshal(old)
	if err := os.WriteFile(filepath.Join(dir, "config.yaml"), b, 0o644); err != nil {
		t.Fatal(err)
	}
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	for _, r := range st.Get().Routing.TaskTable {
		if r.Type == "animation" || r.Kind == "animation" {
			t.Fatalf("动画行应在升级时摘掉：%+v", r)
		}
	}
}

func TestValidEffort(t *testing.T) {
	for e, want := range map[string]bool{
		"":        true,
		"none":    true,
		"low":     true,
		"medium":  true,
		"high":    true,
		"xhigh":   true,
		"max":     true,
		"off":     false,
		"minimal": false,
		"低":       false,
		"ultra":   false,
	} {
		if ValidEffort(e) != want {
			t.Errorf("ValidEffort(%q) 应为 %v", e, want)
		}
	}
}

func TestNormalizeEffort(t *testing.T) {
	for raw, want := range map[string]string{
		"":           "",
		"   ":        "",
		"none":       "none",
		" OFF ":      "none",
		"Disabled":   "none",
		"minimal":    "low",
		" MINIMAL\n": "low",
		"low":        "low",
		"Medium":     "medium",
		"HIGH":       "high",
		"xhigh":      "xhigh",
		"MAX":        "max",
		"unknown":    "",
		"低":          "",
	} {
		if got := NormalizeEffort(raw); got != want {
			t.Errorf("NormalizeEffort(%q) = %q，想要 %q", raw, got, want)
		}
	}
}

func TestValidateTaskKind(t *testing.T) {
	c := Default()
	c.Routing.TaskTable = append(c.Routing.TaskTable, TaskType{Type: "x", Kind: "audio"})
	if Validate(c) == nil {
		t.Fatal("不认识的模态应报错")
	}
	c = Default()
	c.Routing.TaskTable = append(c.Routing.TaskTable, TaskType{Type: "x", Kind: "image", MediaTier: "best"})
	if err := Validate(c); err != nil {
		t.Fatalf("媒体行不需要文字档位：%v", err)
	}
}

func TestNumberFormat(t *testing.T) {
	cases := map[float64]string{0: "0", 0.005: "0.0050", 2.41: "2.41", 1119.71: "1,119.71", 99999.5: "99,999.50", 123456.78: "12.35 万", -1234.5: "-1,234.50"}
	for v, want := range cases {
		if got := moneyDigits(v); got != want {
			t.Errorf("moneyDigits(%v) = %q，想要 %q", v, got, want)
		}
	}
	for n, want := range map[int]string{7: "7", 1359: "1,359", 99999: "99,999", 123456: "12.3 万"} {
		if got := Count(n); got != want {
			t.Errorf("Count(%d) = %q，想要 %q", n, got, want)
		}
	}
}

func TestStoreHotReload(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("IMLS_DATA_DIR", dir)
	st, err := Open()
	if err != nil {
		t.Fatal(err)
	}
	if st.Get().Settings.DefaultMode != "balanced" {
		t.Fatalf("默认模式应为 balanced")
	}
	// 模拟外部进程修改 config.yaml 并推进 mtime
	b, _ := os.ReadFile(st.Path())
	updated := strings.Replace(string(b), "default_mode: balanced", "default_mode: save", 1)
	if err := os.WriteFile(st.Path(), []byte(updated), 0o600); err != nil {
		t.Fatal(err)
	}
	future := time.Now().Add(2 * time.Second)
	_ = os.Chtimes(st.Path(), future, future)
	st.lastCheck = time.Time{}
	if got := st.Get().Settings.DefaultMode; got != "save" {
		t.Fatalf("外部修改后应自动热加载为 save，实际 %q", got)
	}
}
