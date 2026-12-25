package media

import (
	"bytes"
	"context"
	"embed"
	"fmt"
	"github.com/imoling/iml-switchboard/internal/config"
	"github.com/imoling/iml-switchboard/internal/procutil"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/imoling/iml-switchboard/internal/core"
)

//go:embed all:remotion_template
var remotionTemplate embed.FS

// CommandRunner 执行一条外部命令，返回 stdout / stderr。注入它可以在测试里替换 npm 与 remotion。
type CommandRunner func(ctx context.Context, dir string, env []string, name string, args ...string) (stdout, stderr string, err error)

// proxyEnv 是 npm install 前要删掉的代理变量（本机代理会把下载卡到几十 KB/s）。
var proxyEnv = []string{"HTTP_PROXY", "HTTPS_PROXY", "ALL_PROXY", "http_proxy", "https_proxy", "all_proxy"}

// defaultRunner 用真实子进程执行命令。
func defaultRunner(ctx context.Context, dir string, env []string, name string, args ...string) (string, string, error) {
	cmd := procutil.CommandContext(ctx, name, args...)
	cmd.Dir = dir
	cmd.Env = env
	var out, errb bytes.Buffer
	cmd.Stdout = &out
	cmd.Stderr = &errb
	err := cmd.Run()
	return out.String(), errb.String(), err
}

// Remotion 负责 make_animation：复制模板工程、让 Claude 改代码、npm 安装、渲染、失败回喂修复。
type Remotion struct {
	// Claude 是写代码用的订阅驱动。
	Claude core.Driver
	// TextRun 是 Claude 订阅不可用时的回退文字模型回调。
	TextRun func(ctx context.Context, prompt string) (string, error)
	// Root 是所有动画工程的根目录。
	Root string
	// Exec 是命令执行器；nil 用真实子进程。
	Exec CommandRunner
	// LookPath 查找可执行文件；nil 用 exec.LookPath。
	LookPath func(string) (string, error)
	// MaxFixRounds 是渲染失败后让 Claude 修复的最多轮数，零值为 2。
	MaxFixRounds int
	// Now 便于测试注入时间。
	Now func() time.Time
}

func (r *Remotion) exec() CommandRunner {
	if r.Exec != nil {
		return r.Exec
	}
	return defaultRunner
}

func (r *Remotion) lookPath(name string) (string, error) {
	if r.LookPath != nil {
		return r.LookPath(name)
	}
	return exec.LookPath(name)
}

func (r *Remotion) root() (string, error) {
	if r.Root != "" {
		return r.Root, nil
	}
	return filepath.Join(config.DataDir(), "animations"), nil
}

func (r *Remotion) fixRounds() int {
	if r.MaxFixRounds > 0 {
		return r.MaxFixRounds
	}
	return 2
}

// Precheck 检查本机依赖：Node 与 Claude 驱动。Node 不存在时返回不可重试的错误。
func (r *Remotion) Precheck() error {
	if _, err := r.lookPath("node"); err != nil {
		return &core.ErrProvider{Summary: "动画需要本机安装 Node：装好 node 与 npm 后重试", Raw: err.Error(), Retryable: false}
	}
	if _, err := r.lookPath("npm"); err != nil {
		return &core.ErrProvider{Summary: "动画需要本机安装 Node：找不到 npm", Raw: err.Error(), Retryable: false}
	}
	if r.Claude == nil && r.TextRun == nil {
		return &core.ErrProvider{Summary: "动画需要可用的代码模型：登录 Claude 或添加按量付费账号", Retryable: false}
	}
	return nil
}

// Prepare 把模板工程复制到 <root>/<jobID>/ 并返回目录；目录已存在时不覆盖已有文件。
func (r *Remotion) Prepare(jobID string) (string, error) {
	root, err := r.root()
	if err != nil {
		return "", &core.ErrProvider{Summary: "无法确定动画工程目录", Raw: err.Error()}
	}
	dir := filepath.Join(root, jobID)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return "", &core.ErrProvider{Summary: "无法创建动画工程目录：" + dir, Raw: err.Error()}
	}
	err = fs.WalkDir(remotionTemplate, "remotion_template", func(p string, de fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, _ := filepath.Rel("remotion_template", p)
		if rel == "." {
			return nil
		}
		dst := filepath.Join(dir, rel)
		if de.IsDir() {
			return os.MkdirAll(dst, 0o755)
		}
		if _, err := os.Stat(dst); err == nil {
			return nil
		}
		b, err := remotionTemplate.ReadFile(p)
		if err != nil {
			return err
		}
		return os.WriteFile(dst, b, 0o644)
	})
	if err != nil {
		return "", &core.ErrProvider{Summary: "复制动画模板失败", Raw: err.Error()}
	}
	return dir, nil
}

// codePrompt 生成让 Claude 改 src/Main.tsx 的提示词。
func codePrompt(spec string, seconds int) string {
	return fmt.Sprintf(`这是一个 Remotion 工程。根据下面的描述修改 src/Main.tsx，做成一段动画。

要求：
- 时长 %d 秒、30fps、1920x1080；把 DURATION_SECONDS 改成 %d
- 只改 src/Main.tsx，不要动其它文件，不要新增依赖
- 保持具名导出 Main 与 DURATION_SECONDS
- 只用 remotion、react 自带的能力（AbsoluteFill、interpolate、spring、Sequence 等），不用外部字体和网络资源
- 改完不用解释，简短回复「已修改」

描述：
%s`, seconds, seconds, spec)
}

// fixPrompt 生成渲染失败后的修复提示词。
func fixPrompt(stderr string) string {
	if len(stderr) > 6000 {
		stderr = stderr[len(stderr)-6000:]
	}
	return "刚才 `npx remotion render Main out.mp4` 失败了，错误输出如下。请只修改 src/Main.tsx 修好它，不要动其它文件，改完简短回复「已修复」。\n\n```\n" + stderr + "\n```"
}

// revisePrompt 生成修改指令的提示词。
func revisePrompt(instruction string, seconds int) string {
	return fmt.Sprintf("在现有 src/Main.tsx 的基础上按下面的指令修改动画。时长仍为 %d 秒、30fps、1920x1080；只改 src/Main.tsx；改完简短回复「已修改」。\n\n指令：\n%s", seconds, instruction)
}

// textCodePrompt 构造发给文字模型的提示词，要求只返回完整 src/Main.tsx 代码块。
func textCodePrompt(currentCode, instruction string) string {
	return fmt.Sprintf(
		"你是一个 Remotion 动画工程师。下面给出了当前 src/Main.tsx 的完整源码，请按要求修改并输出修改后的完整 src/Main.tsx 文件。\n\n"+
			"要求：\n"+
			"- 只返回一个 markdown tsx 代码块，包含完整的 src/Main.tsx 源码\n"+
			"- 保持具名导出 Main 与 DURATION_SECONDS\n"+
			"- 只用 remotion、react 自带的能力，不用外部字体和网络资源\n"+
			"- 不要输出多余解释\n\n"+
			"当前 src/Main.tsx：\n```tsx\n%s\n```\n\n"+
			"修改要求：\n%s",
		currentCode, instruction,
	)
}

type fencedBlock struct {
	lang string
	code string
}

// extractTSX 从文字模型回复中提取 Main.tsx 源码，优先取 tsx/ts/typescript 围栏块，其次取无语言标签的围栏块。
func extractTSX(reply string) (string, bool) {
	lines := strings.Split(strings.ReplaceAll(reply, "\r\n", "\n"), "\n")
	var blocks []fencedBlock
	inFence := false
	lang := ""
	var buf []string
	for _, line := range lines {
		trimmed := strings.TrimSpace(line)
		if !inFence {
			if strings.HasPrefix(trimmed, "```") {
				inFence = true
				tag := strings.ToLower(strings.TrimSpace(strings.TrimPrefix(trimmed, "```")))
				if fields := strings.Fields(tag); len(fields) > 0 {
					lang = fields[0]
				} else {
					lang = ""
				}
				buf = buf[:0]
			}
			continue
		}
		if strings.HasPrefix(trimmed, "```") {
			blocks = append(blocks, fencedBlock{lang: lang, code: strings.TrimSpace(strings.Join(buf, "\n"))})
			inFence = false
			lang = ""
			buf = buf[:0]
			continue
		}
		buf = append(buf, line)
	}

	if code, ok := pickBlock(blocks, func(l string) bool {
		return l == "tsx" || l == "ts" || l == "typescript"
	}); ok {
		return code, true
	}
	if code, ok := pickBlock(blocks, func(l string) bool {
		return l == ""
	}); ok {
		return code, true
	}
	trimmed := strings.TrimSpace(reply)
	if strings.Contains(trimmed, "export const Main") || strings.Contains(trimmed, "export function Main") {
		return trimmed, true
	}
	return "", false
}

func pickBlock(blocks []fencedBlock, match func(lang string) bool) (string, bool) {
	var first string
	for _, b := range blocks {
		if !match(b.lang) || b.code == "" {
			continue
		}
		if strings.Contains(b.code, "Main") && strings.Contains(b.code, "DURATION_SECONDS") {
			return b.code, true
		}
		if first == "" {
			first = b.code
		}
	}
	if first != "" {
		return first, true
	}
	return "", false
}

// askClaude 优先让 Claude 驱动改代码；不可用或失败时回退到 TextRun 直接改写 src/Main.tsx。
func (r *Remotion) askClaude(ctx context.Context, dir, prompt string) error {
	var claudeErr error
	if r.Claude != nil {
		task := &core.Task{Kind: core.KindAnimation, Engine: "remotion", ProjectDir: dir, Prompt: prompt, Source: "media", CreatedAt: time.Now()}
		_, claudeErr = r.Claude.Run(ctx, task, core.Target{Lane: core.LaneClaudeSub, Provider: "claude", Model: "sonnet"}, nil)
		if claudeErr == nil {
			return nil
		}
		if ctx.Err() != nil {
			return claudeErr
		}
	}
	if r.TextRun == nil {
		if claudeErr != nil {
			return claudeErr
		}
		return &core.ErrProvider{Summary: "动画需要可用的代码模型：登录 Claude 或添加按量付费账号", Retryable: false}
	}
	err := r.askText(ctx, dir, prompt)
	if err != nil && claudeErr != nil {
		return &core.ErrProvider{
			Summary:   "Claude 不可用，且回退文字模型失败：" + firstLine(err.Error()),
			Raw:       fmt.Sprintf("claude: %v\ntext: %v", claudeErr, err),
			Retryable: true,
		}
	}
	return err
}

func (r *Remotion) askText(ctx context.Context, dir, instruction string) error {
	mainPath := filepath.Join(dir, "src", "Main.tsx")
	curBytes, err := os.ReadFile(mainPath)
	if err != nil {
		return &core.ErrProvider{Summary: "读取动画源码失败：" + mainPath, Raw: err.Error()}
	}
	reply, err := r.TextRun(ctx, textCodePrompt(string(curBytes), instruction))
	if err != nil {
		return err
	}
	code, ok := extractTSX(reply)
	if !ok || strings.TrimSpace(code) == "" || !strings.Contains(code, "Main") || !strings.Contains(code, "DURATION_SECONDS") {
		return &core.ErrProvider{Summary: "文字模型未返回有效的 src/Main.tsx（需包含 Main 与 DURATION_SECONDS）", Raw: firstLine(reply), Retryable: true}
	}
	if err := os.WriteFile(mainPath, []byte(code+"\n"), 0o644); err != nil {
		return &core.ErrProvider{Summary: "写入动画源码失败：" + mainPath, Raw: err.Error()}
	}
	return nil
}

func (r *Remotion) npmInstall(ctx context.Context, dir string) error {
	if _, err := os.Stat(filepath.Join(dir, "node_modules", "remotion")); err == nil {
		return nil
	}
	env := stripEnv(os.Environ(), proxyEnv)
	_, stderr, err := r.exec()(ctx, dir, env, "npm", "install", "--no-audit", "--no-fund", "--loglevel=error")
	if err != nil {
		return &core.ErrProvider{Summary: "动画依赖安装失败：npm install 出错", Raw: stderr + "\n" + err.Error(), Retryable: true}
	}
	return nil
}

func (r *Remotion) render(ctx context.Context, dir string) (string, error) {
	_, stderr, err := r.exec()(ctx, dir, os.Environ(), "npx", "remotion", "render", "Main", "out.mp4")
	if err != nil {
		return stderr + "\n" + err.Error(), err
	}
	return "", nil
}

// Build 走完整流程：复制模板 → Claude 改代码 → npm install → 渲染（失败回喂修复，最多两轮）。返回 out.mp4 路径。
func (r *Remotion) Build(ctx context.Context, jobID string, task *core.Task, progress func(pct float64, status string)) (string, string, error) {
	if progress == nil {
		progress = func(float64, string) {}
	}
	if err := r.Precheck(); err != nil {
		return "", "", err
	}
	dir, err := r.Prepare(jobID)
	if err != nil {
		return "", "", err
	}
	progress(0.1, "running")
	if err := r.askClaude(ctx, dir, codePrompt(task.Prompt, secondsOf(task))); err != nil {
		return "", dir, err
	}
	progress(0.4, "running")
	out, err := r.installAndRender(ctx, dir, progress)
	return out, dir, err
}

// Revise 在已有目录上按指令再跑一轮改代码与渲染。
func (r *Remotion) Revise(ctx context.Context, dir, instruction string, task *core.Task, progress func(pct float64, status string)) (string, error) {
	if progress == nil {
		progress = func(float64, string) {}
	}
	if err := r.Precheck(); err != nil {
		return "", err
	}
	if _, err := os.Stat(filepath.Join(dir, "src", "Main.tsx")); err != nil {
		return "", &core.ErrProvider{Summary: "动画工程目录已不存在：" + dir, Raw: err.Error()}
	}
	progress(0.1, "running")
	if err := r.askClaude(ctx, dir, revisePrompt(instruction, secondsOf(task))); err != nil {
		return "", err
	}
	progress(0.4, "running")
	return r.installAndRender(ctx, dir, progress)
}

func (r *Remotion) installAndRender(ctx context.Context, dir string, progress func(float64, string)) (string, error) {
	if err := r.npmInstall(ctx, dir); err != nil {
		return "", err
	}
	progress(0.6, "running")
	var lastErr string
	for round := 0; round <= r.fixRounds(); round++ {
		stderr, err := r.render(ctx, dir)
		if err == nil {
			out := filepath.Join(dir, "out.mp4")
			if _, err := os.Stat(out); err != nil {
				return "", &core.ErrProvider{Summary: "动画渲染结束但没有产物文件", Raw: stderr, Retryable: true}
			}
			return out, nil
		}
		lastErr = stderr
		if ctx.Err() != nil {
			return "", &core.ErrProvider{Summary: "动画渲染被中断", Raw: stderr, Retryable: true}
		}
		if round == r.fixRounds() {
			break
		}
		progress(0.6+0.1*float64(round+1), "running")
		if err := r.askClaude(ctx, dir, fixPrompt(stderr)); err != nil {
			return "", err
		}
	}
	return "", &core.ErrProvider{Summary: "动画渲染失败：自动修复两轮仍未通过", Raw: lastErr, Retryable: true}
}

// stripEnv 删掉指定变量。
func stripEnv(env []string, names []string) []string {
	out := make([]string, 0, len(env))
	for _, kv := range env {
		k, _, _ := strings.Cut(kv, "=")
		drop := false
		for _, n := range names {
			if k == n {
				drop = true
				break
			}
		}
		if !drop {
			out = append(out, kv)
		}
	}
	return out
}

// runAnimationJob 在后台跑动画任务；instruction 非空表示在已有目录上修改。
func (d *MediaDriver) runAnimationJob(job *core.Job, task *core.Task, outPath, instruction string, emit func(core.Event), done chan struct{}) {
	defer d.finish(job.ID, done)
	ctx, cancel := context.WithTimeout(context.Background(), d.opt.JobTimeout*3)
	defer cancel()
	d.mu.Lock()
	d.active[job.ID] = &activeJob{cancel: cancel}
	d.mu.Unlock()

	progress := func(pct float64, status string) {
		if ctx.Err() != nil {
			return
		}
		d.update(job.ID, emit, func(j *core.Job) {
			j.Status = status
			if pct > j.Progress {
				j.Progress = pct
			}
		})
	}
	var mp4, dir string
	var err error
	if instruction == "" {
		mp4, dir, err = d.remotion.Build(ctx, job.ID, task, progress)
	} else {
		dir = job.CodeDir
		mp4, err = d.remotion.Revise(ctx, dir, instruction, task, progress)
	}
	if err != nil {
		if ctx.Err() == context.Canceled {
			return // 用户取消，状态已由 Cancel 写好
		}
		msg, _ := classifyJobError(err)
		d.update(job.ID, emit, func(j *core.Job) {
			j.Status = "failed"
			j.Error = msg
			j.CodeDir = dir
		})
		return
	}
	if err := copyFile(mp4, outPath); err != nil {
		d.update(job.ID, emit, func(j *core.Job) {
			j.Status = "failed"
			j.Error = "复制动画产物失败：" + firstLine(err.Error())
			j.CodeDir = dir
		})
		return
	}
	d.update(job.ID, emit, func(j *core.Job) {
		j.Status = "done"
		j.Progress = 1
		j.ResultPath = outPath
		j.CodeDir = dir
	})
}

func copyFile(src, dst string) error {
	b, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	return os.WriteFile(dst, b, 0o644)
}
