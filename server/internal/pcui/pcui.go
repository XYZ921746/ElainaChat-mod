// Package pcui 是 AI 操作 Windows 应用窗口的执行层（CUA 式：窗口对象 + UI Automation 树 + 窗口消息投递）。
//
// 安全边界：只对 Windows 提供实现；HTTP 层判本机 + 总开关 + 权限档，前端判应用级授权与系统输入开关。
// 默认输入走窗口消息投递（不改前台、不碰系统键鼠队列）；系统键鼠输入（use_system_input）要求目标窗口在前台。
package pcui

import (
	"encoding/base64"
	"fmt"
	"strconv"
	"strings"
	"time"
)

// Result 是动作的执行结果。
// ImageBase64 非空时由前端转成下一条模型请求的附图；Windows/Elems 给前端维护窗口对象与元素快照。
type Result struct {
	OK           bool         `json:"ok"`
	Text         string       `json:"text"`
	ImageBase64  string       `json:"imageBase64,omitempty"`
	ImageMime    string       `json:"imageMime,omitempty"`
	ScreenWidth  int          `json:"screenWidth,omitempty"`
	ScreenHeight int          `json:"screenHeight,omitempty"`
	ImageWidth   int          `json:"imageWidth,omitempty"`
	ImageHeight  int          `json:"imageHeight,omitempty"`
	Windows      []WindowInfo `json:"windows,omitempty"`
	Elems        []TreeElem   `json:"elems,omitempty"`
}

// WindowInfo 是一条窗口对象信息。ID 形如 "w:<hex>"，由调用方原样传给后续动作。
type WindowInfo struct {
	ID         string `json:"id"`
	Title      string `json:"title"`
	App        string `json:"app"`
	X          int    `json:"x"`
	Y          int    `json:"y"`
	Width      int    `json:"width"`
	Height     int    `json:"height"`
	Foreground bool   `json:"foreground"`
	Minimized  bool   `json:"minimized"`
}

// TreeElem 是控件树里的一个元素（编号 1 起；X/Y 为窗口截图坐标里的中心点）。
type TreeElem struct {
	Ref  int    `json:"ref"`
	Name string `json:"name"`
	X    int    `json:"x"`
	Y    int    `json:"y"`
	W    int    `json:"w"`
	H    int    `json:"h"`
}

// 动作名：与前端 agent.js 的 pc_ui_action 枚举（英文 action）一一对应（映射表在前端）。
const (
	ActionStatus     = "电脑状态"
	ActionWindows    = "电脑窗口列表"
	ActionTree       = "电脑控件树"
	ActionScreenshot = "电脑窗口截图"
	ActionClick      = "电脑点击"
	ActionDrag       = "电脑拖拽"
	ActionScroll     = "电脑滚动"
	ActionType       = "电脑输入"
	ActionKey        = "电脑按键"
	ActionActivate   = "电脑激活"
	ActionOpen       = "电脑打开"
	ActionWait       = "电脑等待"
)

// 参数上限：防止模型一条指令把界面撑爆或长时间挂住请求。
const (
	MaxTextRunes     = 2000
	MaxWaitMs        = 30000
	DefaultWaitMs    = 500
	MaxDragMs        = 5000
	DefaultDragMs    = 300
	MaxScrollTicks   = 50
	DefaultTicks     = 3
	DefaultTreeElems = 120
	MaxTreeElems     = 400
	DefaultTreeDepth = 12
	MaxTreeDepth     = 32
)

func fail(format string, args ...any) Result {
	return Result{OK: false, Text: fmt.Sprintf(format, args...)}
}

func pString(params map[string]any, key string) string {
	v, ok := params[key]
	if !ok || v == nil {
		return ""
	}
	if s, ok := v.(string); ok {
		return strings.TrimSpace(s)
	}
	return strings.TrimSpace(fmt.Sprintf("%v", v))
}

func pInt(params map[string]any, key string, fallback int) int {
	v, ok := params[key]
	if !ok || v == nil {
		return fallback
	}
	switch x := v.(type) {
	case float64:
		return int(x)
	case int64:
		return int(x)
	case int:
		return x
	case string:
		text := strings.TrimSpace(x)
		if text == "" {
			return fallback
		}
		// 去掉模型可能带上的引号或箭头（"→ 500"）
		if n, err := strconv.Atoi(text); err == nil {
			return n
		}
	}
	return fallback
}

func pBool(params map[string]any, key string) bool {
	v, ok := params[key]
	if !ok || v == nil {
		return false
	}
	switch x := v.(type) {
	case bool:
		return x
	case string:
		return strings.ToLower(strings.TrimSpace(x)) == "true"
	case float64:
		return x != 0
	}
	return false
}

// Run 执行一条电脑窗口操作。action 为中文动作名，params 为结构化参数。
func Run(action string, params map[string]any) Result {
	action = strings.TrimSpace(action)
	switch action {
	case ActionStatus:
		return runStatus()
	case ActionWindows:
		return runWindows()
	case ActionTree:
		return runTree(params)
	case ActionScreenshot:
		return runScreenshot(params)
	case ActionClick:
		return runClick(params)
	case ActionDrag:
		return runDrag(params)
	case ActionScroll:
		return runScroll(params)
	case ActionType:
		return runType(params)
	case ActionKey:
		return runKey(params)
	case ActionActivate:
		return runActivate(params)
	case ActionOpen:
		return runOpen(params)
	case ActionWait:
		return runWait(params)
	default:
		return fail("未知的电脑操作：%s。", action)
	}
}

func windowParam(params map[string]any) (string, *Result) {
	window := pString(params, "window")
	if window == "" {
		r := fail("这个动作需要窗口：先调「电脑窗口列表」拿到窗口 id，选中窗口（电脑选择窗口）或把 id 传给 window 参数。")
		return "", &r
	}
	return window, nil
}

func runStatus() Result {
	text, err := platformStatus()
	if err != nil {
		return fail("读取电脑状态失败：%v", err)
	}
	return Result{OK: true, Text: text}
}

func runWindows() Result {
	list, err := platformWindows()
	if err != nil {
		return fail("枚举窗口失败：%v", err)
	}
	if len(list) == 0 {
		return Result{OK: true, Text: "没有找到带标题的可见窗口。"}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("当前可见窗口（共 %d 个；坐标是窗口在屏幕上的位置与大小）：\n", len(list)))
	for _, w := range list {
		mark := ""
		if w.Foreground {
			mark = "【前台】"
		}
		if w.Minimized {
			mark += "【最小化】"
		}
		app := w.App
		if app == "" {
			app = "未知程序"
		}
		b.WriteString(fmt.Sprintf("- %s %s%s（%s，位置 %d,%d，大小 %dx%d）\n", w.ID, mark, w.Title, app, w.X, w.Y, w.Width, w.Height))
	}
	b.WriteString("用法：把某个窗口的 id 交给「电脑选择窗口」（或 window 参数），再「电脑控件树」/「电脑窗口截图」看内容；" +
		"点击/输入/按键默认用窗口消息投递（不改前台），要系统键鼠输入传 use_system_input。")
	return Result{OK: true, Text: b.String(), Windows: list}
}

func runTree(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	maxElems := pInt(params, "max_elements", DefaultTreeElems)
	if maxElems < 1 {
		maxElems = 1
	}
	if maxElems > MaxTreeElems {
		maxElems = MaxTreeElems
	}
	maxDepth := pInt(params, "max_depth", DefaultTreeDepth)
	if maxDepth < 1 {
		maxDepth = 1
	}
	if maxDepth > MaxTreeDepth {
		maxDepth = MaxTreeDepth
	}
	elems, title, err := platformTree(window, maxElems, maxDepth)
	if err != nil {
		return fail("读取控件树失败：%v（可以改用「电脑窗口截图」看画面）", err)
	}
	if len(elems) == 0 {
		return Result{OK: true, Text: fmt.Sprintf("窗口 %s 没有可读的控件元素（可能是自绘界面或游戏画面）：改用「电脑窗口截图」看画面并点坐标。", title)}
	}
	var b strings.Builder
	b.WriteString(fmt.Sprintf("窗口「%s」的控件树（共 %d 个元素；坐标是窗口截图里的像素中心点，可直接用于点击）：\n", title, len(elems)))
	for _, e := range elems {
		b.WriteString(fmt.Sprintf("#%d %s — 中心(%d,%d) 矩形(%d,%d,%dx%d)\n", e.Ref, e.Name, e.X, e.Y, e.X-e.W/2, e.Y-e.H/2, e.W, e.H))
	}
	b.WriteString("元素引用（如 #3）可用于「电脑点击」/「电脑输入」的 element 参数；界面变化后旧编号作废，要重新读树。")
	return Result{OK: true, Text: b.String(), Elems: elems}
}

func runScreenshot(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	data, winW, winH, imgW, imgH, title, err := platformScreenshot(window)
	if err != nil {
		return fail("窗口截图失败：%v", err)
	}
	note := ""
	if imgW == winW && imgH == winH {
		note = fmt.Sprintf("窗口「%s」截图 %d×%d 像素（与窗口坐标 1:1，点击坐标直接按图片像素读，以窗口左上为原点）。", title, winW, winH)
	} else {
		note = fmt.Sprintf("窗口「%s」截图：窗口 %d×%d 像素，图片缩放为 %d×%d（x 乘 %.2f、y 乘 %.2f 才是窗口坐标）。",
			title, winW, winH, imgW, imgH, float64(winW)/float64(max(1, imgW)), float64(winH)/float64(max(1, imgH)))
	}
	return Result{
		OK:           true,
		Text:         note + "画面附在下一条消息里。",
		ImageBase64:  base64.StdEncoding.EncodeToString(data),
		ImageMime:    "image/jpeg",
		ScreenWidth:  winW,
		ScreenHeight: winH,
		ImageWidth:   imgW,
		ImageHeight:  imgH,
	}
}

func parseXY(params map[string]any) (int, int, bool) {
	for _, key := range []string{"x", "y"} {
		if _, ok := params[key]; !ok {
			return 0, 0, false
		}
	}
	return pInt(params, "x", 0), pInt(params, "y", 0), true
}

func buttonOf(params map[string]any) (string, error) {
	button := strings.ToLower(pString(params, "button"))
	if button == "" || button == "left" || button == "left_click" || button == "左键" || button == "单击" {
		return "left", nil
	}
	switch button {
	case "right", "right_click", "右键":
		return "right", nil
	case "double", "double_click", "双击":
		return "double", nil
	case "middle", "middle_click", "中键":
		return "middle", nil
	}
	return "", fmt.Errorf("不认识的鼠标按钮：%s（可用 left / right / double / middle）", button)
}

func runClick(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	x, y, ok := parseXY(params)
	if !ok {
		r := fail("电脑点击需要坐标：x 与 y（窗口截图里的像素坐标；也可以给 element 引用 #N）。")
		return r
	}
	button, err := buttonOf(params)
	if err != nil {
		return fail("%v", err)
	}
	useSys := pBool(params, "use_system_input")
	if err := platformClick(window, x, y, button, useSys); err != nil {
		return fail("点击失败：%v", err)
	}
	how := "窗口消息投递"
	if useSys {
		how = "系统鼠标"
	}
	return Result{OK: true, Text: fmt.Sprintf("已在窗口坐标 (%d,%d) %s（%s）。distpatched 不证明生效 —— 下一步用「电脑窗口截图」或「电脑控件树」观察结果。",
		x, y, map[string]string{"left": "左键单击", "right": "右键单击", "double": "双击", "middle": "中键单击"}[button], how)}
}

func runDrag(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	x, y, ok := parseXY(params)
	if !ok {
		return fail("电脑拖拽需要起点 x、y 与终点 to_x、to_y。")
	}
	if _, ok := params["to_x"]; !ok {
		return fail("电脑拖拽需要起点 x、y 与终点 to_x、to_y。")
	}
	if _, ok := params["to_y"]; !ok {
		return fail("电脑拖拽需要起点 x、y 与终点 to_x、to_y。")
	}
	toX := pInt(params, "to_x", 0)
	toY := pInt(params, "to_y", 0)
	ms := pInt(params, "duration_ms", DefaultDragMs)
	if ms < 50 {
		ms = 50
	}
	if ms > MaxDragMs {
		ms = MaxDragMs
	}
	useSys := pBool(params, "use_system_input")
	if err := platformDrag(window, x, y, toX, toY, ms, useSys); err != nil {
		return fail("拖拽失败：%v", err)
	}
	how := "窗口消息投递"
	if useSys {
		how = "系统鼠标"
	}
	return Result{OK: true, Text: fmt.Sprintf("已从 (%d,%d) 拖到 (%d,%d)（按住左键 %d 毫秒，%s）。下一步用截图/控件树观察结果。", x, y, toX, toY, ms, how)}
}

func runScroll(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	x, y, ok := parseXY(params)
	if !ok {
		return fail("电脑滚动需要坐标 x、y 与方向 direction（up / down）。")
	}
	var down bool
	dirText := strings.ToLower(pString(params, "direction"))
	if dirText == "" {
		return fail("电脑滚动需要坐标 x、y 与方向 direction（up / down）。")
	}
	switch dirText {
	case "上", "up", "向上":
		down = false
	case "下", "down", "向下":
		down = true
	default:
		return fail("电脑滚动的 direction 只能是 up 或 down。")
	}
	scrTicks := pInt(params, "amount", DefaultTicks)
	if scrTicks < 1 {
		scrTicks = 1
	}
	if scrTicks > MaxScrollTicks {
		scrTicks = MaxScrollTicks
	}
	if err := platformScroll(window, x, y, down, scrTicks); err != nil {
		return fail("滚动失败：%v", err)
	}
	dir := "向上"
	if down {
		dir = "向下"
	}
	return Result{OK: true, Text: fmt.Sprintf("已在 (%d,%d) %s滚动 %d 格（系统滚轮，要求窗口在前台）。下一步用截图/控件树观察结果。", x, y, dir, scrTicks)}
}

func runType(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	text := pString(params, "text")
	if text == "" {
		return fail("电脑输入需要 text（要输入的文字）。")
	}
	if n := len([]rune(text)); n > MaxTextRunes {
		return fail("要输入的文字过长（%d 字符，上限 %d 字符）。请分成几次输入。", n, MaxTextRunes)
	}
	useSys := pBool(params, "use_system_input")
	if err := platformType(window, text, useSys); err != nil {
		return fail("输入文字失败：%v", err)
	}
	how := "窗口消息投递"
	if useSys {
		how = "系统键盘"
	}
	return Result{OK: true, Text: fmt.Sprintf("已向窗口输入 %d 个字符（%s）。下一步用截图/控件树确认结果。", len([]rune(text)), how)}
}

func runKey(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	spec := pString(params, "key")
	if spec == "" {
		return fail("电脑按键需要 key（如 Enter / Esc / Tab / Ctrl+C / Alt+F4）。")
	}
	if len([]rune(spec)) > 64 {
		return fail("按键写法过长：%s。", spec)
	}
	useSys := pBool(params, "use_system_input")
	if err := platformKey(window, spec, useSys); err != nil {
		return fail("按键失败：%v", err)
	}
	how := "窗口消息投递"
	if useSys {
		how = "系统键盘"
	}
	return Result{OK: true, Text: fmt.Sprintf("已按键 %s（%s）。下一步用截图/控件树确认结果。", spec, how)}
}

func runActivate(params map[string]any) Result {
	window, bad := windowParam(params)
	if bad != nil {
		return *bad
	}
	title, err := platformActivate(window)
	if err != nil {
		return fail("激活窗口失败：%v", err)
	}
	return Result{OK: true, Text: fmt.Sprintf("已把窗口「%s」带到前台。", title)}
}

func runOpen(params map[string]any) Result {
	target := pString(params, "target")
	if target == "" {
		return fail("电脑打开需要 target（应用名或路径，如 notepad / calc / C:\\路径\\程序.exe）。")
	}
	if len([]rune(target)) > 512 || strings.ContainsAny(target, "\r\n\x00") {
		return fail("要打开的应用名或路径不合法。")
	}
	if err := platformOpen(target); err != nil {
		return fail("打开失败：%v", err)
	}
	return Result{OK: true, Text: fmt.Sprintf("已请求启动：%s。等它出现窗口后用「电脑窗口列表」找到它。", target)}
}

func runWait(params map[string]any) Result {
	ms := pInt(params, "ms", DefaultWaitMs)
	if ms < 1 {
		ms = 1
	}
	if ms > MaxWaitMs {
		ms = MaxWaitMs
	}
	time.Sleep(time.Duration(ms) * time.Millisecond)
	return Result{OK: true, Text: fmt.Sprintf("已等待 %d 毫秒。", ms)}
}
