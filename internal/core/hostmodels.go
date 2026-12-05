package core

import "strings"

// RouterModels 是公布给宿主的路由型号：自动分档、智能分派和三个档位。
var RouterModels = []struct{ ID, Name string }{
	{"router-auto", "Switchboard 自动分档"},
	{"router-smart", "Switchboard 智能分派"},
	{"router-high", "Switchboard 高档"},
	{"router-mid", "Switchboard 中档"},
	{"router-low", "Switchboard 低档"},
}

// DesktopModels 是 Claude Desktop 菜单里的型号。它只收 Claude 家的型号名，一个不合规整张表都作废，
// 所以借四个名字占位：ID 写进它的配置，Label 显示在菜单上，请求按 Router 走。第一行是默认。
var DesktopModels = []struct{ ID, Router, Label string }{
	{"claude-sonnet-5", "router-auto", "自动分档"},
	{"claude-opus-5", "router-high", "高档"},
	{"claude-sonnet-4-6", "router-mid", "中档"},
	{"claude-haiku-5-5", "router-low", "低档"},
}

// HostTierNote 说明档位是应用通过哪个型号名点的。Claude Code 的主对话、子代理、起标题分别用
// Opus、Sonnet、Haiku 三个位置的型号，用户在 /model 里选的只管主对话；不写清楚，记录里像是跳了档。
// 不是经型号名点的档位（MCP 参数、重做）返回空。
func HostTierNote(host, hostModel string) string {
	if host == "claude_desktop" {
		hostModel = DesktopRoute(hostModel) // 它菜单里是借来的名字，写实际选的那一项
	}
	m := strings.ToLower(hostModel)
	if m == "" || !(strings.HasPrefix(m, "router-") || strings.HasPrefix(m, "claude") || m == "opus" || m == "sonnet" || m == "haiku" || m == "fable") {
		return ""
	}
	if host == "claude_code" || host == "winwork" {
		switch {
		case strings.Contains(m, "haiku") || m == "router-low":
			return "应用点名 " + hostModel + "（Claude Code 起标题、做摘要这类后台请求用它）"
		case strings.Contains(m, "sonnet") || m == "router-mid":
			return "应用点名 " + hostModel + "（Claude Code 的子代理多半用它）"
		}
	}
	return "应用点名 " + hostModel
}

// GuessMediaKind 按型号名认出图、出视频型号：自定义服务只报名字，没有类别。认不出返回空串，当文本型号。
func GuessMediaKind(id string) string {
	m := strings.ToLower(id)
	for _, w := range []string{"video", "sora", "veo", "kling", "seedance", "hailuo"} {
		if strings.Contains(m, w) {
			return "video"
		}
	}
	for _, w := range []string{"image", "dall-e", "imagen", "flux", "seedream", "midjourney"} {
		if strings.Contains(m, w) {
			return "image"
		}
	}
	return ""
}

// RefImageUnsupported 认出只能文生图、不接参考图的型号：DALL·E 3、名字带 t2i 的、Imagen。
func RefImageUnsupported(id string) bool {
	m := strings.ToLower(id)
	for _, w := range []string{"dall-e-3", "t2i", "imagen"} {
		if strings.Contains(m, w) {
			return true
		}
	}
	return false
}

// DesktopRoute 把 Claude Desktop 选的型号名换成路由型号；不是借的名字就原样返回。
func DesktopRoute(model string) string {
	id := strings.TrimSuffix(strings.ToLower(model), "[1m]")
	for _, m := range DesktopModels {
		if m.ID == id {
			return m.Router
		}
	}
	return model
}
