package media

import (
	"context"
	"encoding/json"
	"errors"
	"math"
	"net/http"
	"strconv"
	"strings"

	"github.com/imoling/iml-switchboard/internal/core"
	"github.com/imoling/iml-switchboard/internal/lanes/api"
)

var arkRatioCandidates = []struct {
	label string
	val   float64
}{
	{"21:9", 21.0 / 9.0},
	{"16:9", 16.0 / 9.0},
	{"4:3", 4.0 / 3.0},
	{"1:1", 1.0},
	{"3:4", 3.0 / 4.0},
	{"9:16", 9.0 / 16.0},
}

// arkRatio 把尺寸规范化为火山方舟支持的 ratio 枚举；i2v / flf2v 模式下非空尺寸统一用 adaptive。
func arkRatio(size string, hasFrame bool) string {
	s := strings.ToLower(strings.TrimSpace(size))
	if s == "" {
		return ""
	}
	if hasFrame {
		return "adaptive"
	}
	switch s {
	case "adaptive", "16:9", "9:16", "1:1", "4:3", "3:4", "21:9":
		return s
	}
	parts := strings.FieldsFunc(s, func(r rune) bool {
		return r == 'x' || r == '*' || r == '×'
	})
	if len(parts) != 2 {
		return ""
	}
	w, errW := strconv.Atoi(strings.TrimSpace(parts[0]))
	h, errH := strconv.Atoi(strings.TrimSpace(parts[1]))
	if errW != nil || errH != nil || w <= 0 || h <= 0 {
		return ""
	}
	r := float64(w) / float64(h)
	best := arkRatioCandidates[0].label
	bestDiff := math.Abs(math.Log(r / arkRatioCandidates[0].val))
	for _, c := range arkRatioCandidates[1:] {
		if d := math.Abs(math.Log(r / c.val)); d < bestDiff {
			best = c.label
			bestDiff = d
		}
	}
	return best
}

// rejectsArkRatio 判断上游是不是因为 ratio 参数返回 400 InvalidParameter。
func rejectsArkRatio(err error) bool {
	if err == nil {
		return false
	}
	var text string
	var pe *core.ErrProvider
	if errors.As(err, &pe) {
		text = pe.Summary + " " + pe.Raw
	} else {
		text = err.Error()
	}
	lower := strings.ToLower(text)
	if !containsWord(lower, "ratio") {
		return false
	}
	return strings.Contains(lower, "400") || strings.Contains(lower, "invalidparameter")
}

// containsWord 判断 word 是否作为独立单词出现在 s 中，避免把 "duration" 误判成 "ratio"。
func containsWord(s, word string) bool {
	isWordChar := func(b byte) bool {
		return (b >= 'a' && b <= 'z') || (b >= '0' && b <= '9')
	}
	for start := 0; start <= len(s)-len(word); {
		idx := strings.Index(s[start:], word)
		if idx < 0 {
			return false
		}
		pos := start + idx
		end := pos + len(word)
		leftOK := pos == 0 || !isWordChar(s[pos-1])
		rightOK := end == len(s) || !isWordChar(s[end])
		if leftOK && rightOK {
			return true
		}
		start = pos + 1
	}
	return false
}

// ArkVideo 通过火山方舟 /contents/generations/tasks 生成视频（doubao-seedance-2-0-fast-260128 等）。
//
// TODO(未实测)：按火山方舟官方文档的形状编写：POST 建任务返回 {id}，GET /tasks/{id} 返回
// {status: queued|running|succeeded|failed|cancelled, content:{video_url}, error:{code,message}}，DELETE 取消。
// 时长与比例作为顶层 duration / ratio 传，若线上要求写在 text 里（"--duration 5"），改 Submit 即可。
type ArkVideo struct {
	Account api.Account
	Client  *http.Client
}

// Name 返回供应商名。
func (p *ArkVideo) Name() string { return "ark" }

func (p *ArkVideo) base() string {
	if p.Account.BaseURL != "" {
		return p.Account.BaseURL
	}
	return DefaultArkBaseURL
}

// Submit 建任务。
func (p *ArkVideo) Submit(ctx context.Context, req VideoRequest) (string, error) {
	headers, err := bearer(p.Account)
	if err != nil {
		return "", err
	}
	content := []map[string]interface{}{{"type": "text", "text": req.Prompt}}
	refs := req.videoRefs()
	switch {
	case req.LastImagePath != "":
		if len(refs) > 0 {
			u, err := imageDataURL(refs[0])
			if err != nil {
				return "", err
			}
			content = append(content, map[string]interface{}{"type": "image_url", "image_url": map[string]string{"url": u}, "role": "first_frame"})
		}
		u, err := imageDataURL(req.LastImagePath)
		if err != nil {
			return "", err
		}
		content = append(content, map[string]interface{}{"type": "image_url", "image_url": map[string]string{"url": u}, "role": "last_frame"})
	case len(refs) > 1:
		us, err := refDataURLs(refs)
		if err != nil {
			return "", err
		}
		for _, u := range us {
			content = append(content, map[string]interface{}{"type": "image_url", "image_url": map[string]string{"url": u}, "role": "reference_image"})
		}
	case len(refs) == 1:
		u, err := imageDataURL(refs[0])
		if err != nil {
			return "", err
		}
		content = append(content, map[string]interface{}{"type": "image_url", "image_url": map[string]string{"url": u}, "role": "first_frame"})
	}
	body := map[string]interface{}{"model": req.Model, "content": content, "watermark": false}
	if req.Seconds > 0 {
		body["duration"] = req.Seconds
	}
	hasFrame := req.LastImagePath != "" || len(refs) == 1
	if ratio := arkRatio(req.Size, hasFrame); ratio != "" {
		body["ratio"] = ratio
	}
	url := joinURL(p.base(), "/contents/generations/tasks")
	var raw []byte
	for {
		raw, err = doJSON(ctx, p.Client, p.Name(), http.MethodPost, url, headers, body)
		if err == nil {
			break
		}
		cur, hasRatio := body["ratio"].(string)
		if !hasRatio || !rejectsArkRatio(err) {
			return "", err
		}
		if cur != "adaptive" {
			body["ratio"] = "adaptive"
		} else {
			delete(body, "ratio")
		}
	}
	var r struct {
		ID    string `json:"id"`
		Error *struct {
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil || r.ID == "" {
		msg := "回包里没有任务 ID"
		if r.Error != nil && r.Error.Message != "" {
			msg = firstLine(r.Error.Message)
		}
		return "", &core.ErrProvider{Summary: "ark 提交视频任务失败：" + msg, Raw: string(raw), Retryable: true}
	}
	return r.ID, nil
}

// Poll 查任务。
func (p *ArkVideo) Poll(ctx context.Context, ref string) (VideoStatus, error) {
	headers, err := bearer(p.Account)
	if err != nil {
		return VideoStatus{}, err
	}
	raw, err := doJSON(ctx, p.Client, p.Name(), http.MethodGet, joinURL(p.base(), "/contents/generations/tasks/"+ref), headers, nil)
	if err != nil {
		return VideoStatus{}, err
	}
	var r struct {
		Status  string `json:"status"`
		Content struct {
			VideoURL string `json:"video_url"`
		} `json:"content"`
		Error *struct {
			Code    string `json:"code"`
			Message string `json:"message"`
		} `json:"error"`
	}
	if err := json.Unmarshal(raw, &r); err != nil {
		return VideoStatus{}, &core.ErrProvider{Summary: "ark 回包无法解析：不是合法 JSON", Raw: string(raw), Retryable: true}
	}
	switch strings.ToLower(r.Status) {
	case "succeeded", "completed", "success":
		return VideoStatus{Progress: 1, Done: true, URL: r.Content.VideoURL}, nil
	case "failed", "error":
		msg := "任务失败"
		if r.Error != nil {
			msg = r.Error.Code + " " + r.Error.Message
		}
		return VideoStatus{Done: true, Error: strings.TrimSpace(msg)}, nil
	case "cancelled", "canceled":
		return VideoStatus{Done: true, Error: "任务已取消"}, nil
	case "running":
		return VideoStatus{Progress: 0.5}, nil
	}
	return VideoStatus{Progress: 0.1}, nil
}

// Cancel 取消任务。
func (p *ArkVideo) Cancel(ctx context.Context, ref string) error {
	headers, err := bearer(p.Account)
	if err != nil {
		return err
	}
	_, err = doJSON(ctx, p.Client, p.Name(), http.MethodDelete, joinURL(p.base(), "/contents/generations/tasks/"+ref), headers, nil)
	return err
}
