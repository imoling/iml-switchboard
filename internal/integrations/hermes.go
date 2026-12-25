package integrations

// Hermes Agent 的接入。Hermes 有多个 profile：根目录 ~/.hermes/config.yaml 是 default，
// 其余在 ~/.hermes/profiles/<名字>/config.yaml，用户平时用的往往是后者，所以每份都写。
// 每份写三样：providers 里一个叫 iml-switchboard 的提供商（型号表跟接入页走），
// mcp_servers 里的派活工具，image_gen 指向这个提供商（Hermes 0.23 起生图不读 image_gen.openai.api_key）。
// 接管只把 model.provider 指到这个提供商、model.default 改成 router-auto，原来的 model 段存到数据目录，关掉时放回。
// 用 yaml.Node 改，保留原文件的注释。

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

// hermesProvider 是写进 Hermes providers 段的键，也是 model.provider、image_gen.openai.provider 引用的名字。
const hermesProvider = "iml-switchboard"

// hermesCfgs 列出本机所有 Hermes 配置：先根目录，再各 profile（按名字排）。
func (m *Manager) hermesCfgs() []string {
	var out []string
	if _, err := os.Stat(m.hermesCfg()); err == nil {
		out = append(out, m.hermesCfg())
	}
	profiles, _ := filepath.Glob(filepath.Join(m.home, ".hermes", "profiles", "*", "config.yaml"))
	sort.Strings(profiles)
	return append(out, profiles...)
}

// hermesSavePath 是某份配置接管前 model 段的存放处：根目录沿用老名字，profile 带上名字。
func (m *Manager) hermesSavePath(cfg string) string {
	base := strings.TrimSuffix(takeoverSavePath("hermes"), ".json")
	if cfg == m.hermesCfg() {
		return base + ".yaml"
	}
	return base + "-" + filepath.Base(filepath.Dir(cfg)) + ".yaml"
}

// readHermes 读一份配置，返回文档和顶层键值表。
func readHermes(path string) (*yaml.Node, *yaml.Node, []byte, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, nil, nil, errors.New("本机没有找到 Hermes 的配置")
	}
	doc := &yaml.Node{}
	if err := yaml.Unmarshal(b, doc); err != nil {
		return nil, nil, nil, errors.New("Hermes 配置无法解析：" + err.Error())
	}
	if doc.Kind != yaml.DocumentNode || len(doc.Content) == 0 {
		doc = &yaml.Node{Kind: yaml.DocumentNode, Content: []*yaml.Node{{Kind: yaml.MappingNode}}}
	}
	root := doc.Content[0]
	if root.Kind != yaml.MappingNode {
		return nil, nil, nil, errors.New("Hermes 配置顶层不是键值表")
	}
	return doc, root, b, nil
}

// editHermes 改一份配置；内容没变就不写，变了先备份原文件。
func editHermes(path string, fn func(root *yaml.Node) error) error {
	doc, root, orig, err := readHermes(path)
	if err != nil {
		return err
	}
	if err := fn(root); err != nil {
		return err
	}
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(doc); err != nil {
		return err
	}
	if bytes.Equal(buf.Bytes(), orig) {
		return nil
	}
	_ = os.WriteFile(path+".bak-imls-"+time.Now().Format("20060102-150405"), orig, 0o600)
	return os.WriteFile(path, buf.Bytes(), 0o600)
}

// hermesProviderNode 是 providers.iml-switchboard 的内容。
func (m *Manager) hermesProviderNode() *yaml.Node {
	n := &yaml.Node{Kind: yaml.MappingNode}
	setScalar(n, "name", "Switchboard")
	setScalar(n, "base_url", m.facade+"/v1")
	setScalar(n, "api_key", m.hostKey("hermes"))
	setScalar(n, "transport", "chat_completions")
	models := m.selectedHostModels("hermes")
	if len(models) > 0 {
		setScalar(n, "default_model", models[0].ID)
	}
	mn := &yaml.Node{Kind: yaml.MappingNode}
	for _, h := range models {
		meta := &yaml.Node{Kind: yaml.MappingNode}
		meta.Content = append(meta.Content,
			&yaml.Node{Kind: yaml.ScalarNode, Value: "context_length"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!int", Value: strconv.Itoa(contextOr(h.Context, 200000))},
			&yaml.Node{Kind: yaml.ScalarNode, Value: "supports_vision"},
			&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!bool", Value: strconv.FormatBool(h.Vision)})
		mn.Content = append(mn.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: h.ID}, meta)
	}
	n.Content = append(n.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "models"}, mn)
	return n
}

// writeHermesEntries 把三样东西写进一份配置的顶层表。
func (m *Manager) writeHermesEntries(root *yaml.Node) {
	providers := ensureMap(root, "providers")
	deleteKey(providers, hermesProvider)
	providers.Content = append(providers.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: hermesProvider}, m.hermesProviderNode())

	entry := ensureMap(ensureMap(root, "mcp_servers"), mcpName)
	setScalar(entry, "command", m.exe)
	setSeq(entry, "args", []string{"mcp"})
	setScalar(ensureMap(entry, "env"), "IMLS_HOST", "hermes")

	ig := ensureMap(root, "image_gen")
	setScalar(ig, "provider", "openai")
	oa := ensureMap(ig, "openai")
	setScalar(oa, "provider", hermesProvider)
	// 老版本写的 base_url 会盖过提供商的地址，api_key 已经没人读
	deleteKey(oa, "base_url")
	deleteKey(oa, "api_key")
}

// addToolset 在 profile 自带的 enabled_toolsets 列表里补上派活工具；没有这个列表的配置不加。
func addToolset(root *yaml.Node, name string) {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "enabled_toolsets" || root.Content[i+1].Kind != yaml.SequenceNode {
			continue
		}
		seq := root.Content[i+1]
		for _, it := range seq.Content {
			if it.Value == name {
				return
			}
		}
		seq.Content = append(seq.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: name})
		return
	}
}

func removeToolset(root *yaml.Node, name string) {
	for i := 0; i+1 < len(root.Content); i += 2 {
		if root.Content[i].Value != "enabled_toolsets" || root.Content[i+1].Kind != yaml.SequenceNode {
			continue
		}
		seq := root.Content[i+1]
		kept := seq.Content[:0]
		for _, it := range seq.Content {
			if it.Value != name {
				kept = append(kept, it)
			}
		}
		seq.Content = kept
		return
	}
}

func (m *Manager) hermesSnippet() string {
	return fmt.Sprintf(`# 加到 ~/.hermes/config.yaml，用 profile 的话加到 ~/.hermes/profiles/<名字>/config.yaml
providers:
  %s:
    name: Switchboard
    base_url: %s/v1
    api_key: %s
    transport: chat_completions
    models:
      router-auto: {}
mcp_servers:
  %s:
    command: %s
    args: ["mcp"]
    env:
      IMLS_HOST: hermes
image_gen:
  provider: openai
  openai:
    provider: %s
`, hermesProvider, m.facade, m.hostKey("hermes"), mcpName, m.exe, hermesProvider)
}

// hermesHasIn 看一份配置里有没有我们写的提供商或派活工具。
func hermesHasIn(root *yaml.Node) bool {
	if p := findMap(root, "providers"); p != nil && findMap(p, hermesProvider) != nil {
		return true
	}
	if s := findMap(root, "mcp_servers"); s != nil && findMap(s, mcpName) != nil {
		return true
	}
	return false
}

// hermesHas 是任何一份配置接上了就算接入。
func (m *Manager) hermesHas() bool {
	for _, p := range m.hermesCfgs() {
		if _, root, _, err := readHermes(p); err == nil && hermesHasIn(root) {
			return true
		}
	}
	return false
}

// connectHermes 给每份配置写上提供商、派活工具和生图；已接管的顺带刷新密钥和型号。
func (m *Manager) connectHermes() error {
	cfgs := m.hermesCfgs()
	if len(cfgs) == 0 {
		return errors.New("本机没有找到 Hermes 的配置")
	}
	for _, p := range cfgs {
		if err := editHermes(p, func(root *yaml.Node) error {
			m.writeHermesEntries(root)
			addToolset(root, mcpName)
			return nil
		}); err != nil {
			return fmt.Errorf("%s：%w", hermesLabel(p), err)
		}
	}
	return nil
}

// hermesLabel 是报错里给人看的配置名。
func hermesLabel(path string) string {
	if filepath.Base(filepath.Dir(filepath.Dir(path))) == "profiles" {
		return "Hermes 的 " + filepath.Base(filepath.Dir(path)) + " 配置"
	}
	return "Hermes 的默认配置"
}

// disconnectHermes 先关接管，再把三样东西从每份配置里拿掉。
func (m *Manager) disconnectHermes() error {
	if err := m.setHermesTakeover(false); err != nil {
		return err
	}
	for _, p := range m.hermesCfgs() {
		if err := editHermes(p, func(root *yaml.Node) error {
			if pr := findMap(root, "providers"); pr != nil {
				deleteKey(pr, hermesProvider)
				if len(pr.Content) == 0 {
					deleteKey(root, "providers")
				}
			}
			if s := findMap(root, "mcp_servers"); s != nil {
				deleteKey(s, mcpName)
				if len(s.Content) == 0 {
					deleteKey(root, "mcp_servers")
				}
			}
			removeToolset(root, mcpName)
			if ig := findMap(root, "image_gen"); ig != nil {
				if oa := findMap(ig, "openai"); oa != nil && (findScalar(oa, "provider") == hermesProvider || strings.HasPrefix(findScalar(oa, "base_url"), m.facade)) {
					deleteKey(root, "image_gen")
				}
			}
			return nil
		}); err != nil {
			return fmt.Errorf("%s：%w", hermesLabel(p), err)
		}
	}
	return nil
}

// hermesTakenOverIn 看一份配置的主模型是不是走 Switchboard；老版本的接管写法（provider: custom 加我们的地址）也算。
func (m *Manager) hermesTakenOverIn(root *yaml.Node) bool {
	md := findMap(root, "model")
	if md == nil {
		return false
	}
	p := findScalar(md, "provider")
	return p == hermesProvider || (p == "custom" && findScalar(md, "base_url") == m.facade+"/v1")
}

// hermesTakenOver 是任何一份配置被接管就算开着。
func (m *Manager) hermesTakenOver() bool {
	for _, p := range m.hermesCfgs() {
		if _, root, _, err := readHermes(p); err == nil && m.hermesTakenOverIn(root) {
			return true
		}
	}
	return false
}

// setHermesTakeover 对每份配置开关接管。打开时提供商一并写上（没点过接入也能用），
// 原来的 model 段存到数据目录；关掉时原样放回，原来没有就删掉。Hermes 重启后生效。
func (m *Manager) setHermesTakeover(on bool) error {
	cfgs := m.hermesCfgs()
	if on && len(cfgs) == 0 {
		return errors.New("本机没有找到 Hermes 的配置")
	}
	for _, p := range cfgs {
		save := m.hermesSavePath(p)
		err := editHermes(p, func(root *yaml.Node) error {
			if on {
				if _, err := os.Stat(save); err != nil && !m.hermesTakenOverIn(root) {
					orig := []byte("")
					if md := findMap(root, "model"); md != nil {
						wrap := yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{{Kind: yaml.ScalarNode, Value: "model"}, md}}
						orig, _ = yaml.Marshal(&wrap)
					}
					if err := os.MkdirAll(filepath.Dir(save), 0o700); err != nil {
						return err
					}
					if err := os.WriteFile(save, orig, 0o600); err != nil {
						return err
					}
				}
				m.writeHermesEntries(root)
				addToolset(root, mcpName)
				def := "router-auto"
				if ms := m.selectedHostModels("hermes"); len(ms) > 0 {
					def = ms[0].ID
				}
				md := ensureMap(root, "model")
				setScalar(md, "provider", hermesProvider)
				setScalar(md, "default", def)
				// 老版本接管写进 model 段的地址和密钥，现在由提供商给
				for _, k := range []string{"base_url", "api_key", "key_env"} {
					deleteKey(md, k)
				}
				return nil
			}
			ob, err := os.ReadFile(save)
			if err != nil {
				if m.hermesTakenOverIn(root) {
					deleteKey(root, "model") // 存档丢了：至少别让它指着 Switchboard
				}
				return nil
			}
			deleteKey(root, "model")
			var saved yaml.Node
			if yaml.Unmarshal(ob, &saved) == nil && len(saved.Content) > 0 && saved.Content[0].Kind == yaml.MappingNode {
				if md := findMap(saved.Content[0], "model"); md != nil {
					root.Content = append(root.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "model"}, md)
				}
			}
			return nil
		})
		if err != nil {
			return fmt.Errorf("%s：%w", hermesLabel(p), err)
		}
		if !on {
			_ = os.Remove(save)
		}
	}
	return nil
}

// hermesOriginalModel 是接管前（没接管就是现在）第一份能认出的主模型。
func (m *Manager) hermesOriginalModel() string {
	for _, p := range m.hermesCfgs() {
		src := m.hermesSavePath(p)
		if _, err := os.Stat(src); err != nil {
			src = p
		}
		b, err := os.ReadFile(src)
		if err != nil {
			continue
		}
		var doc struct {
			Model struct {
				Default  string `yaml:"default"`
				Provider string `yaml:"provider"`
			} `yaml:"model"`
		}
		if yaml.Unmarshal(b, &doc) == nil && doc.Model.Default != "" && doc.Model.Provider != hermesProvider {
			return doc.Model.Default
		}
	}
	return ""
}
