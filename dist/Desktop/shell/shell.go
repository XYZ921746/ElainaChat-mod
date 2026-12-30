package main

import (
	"context"
	"encoding/json"
	"math"
	"net/url"
	"strconv"
	"strings"
	"time"

	"github.com/egoist/mygo"
)

type shellEventPayload struct {
	Type      string  `json:"type"`
	ID        string  `json:"id,omitempty"`
	Maximized *bool   `json:"maximized,omitempty"`
	X         float64 `json:"x"`
	Y         float64 `json:"y"`
}

var shellEvent = mygo.NewEvent[shellEventPayload]("elaina:shell")

type shellMessage struct {
	Type   string  `json:"type"`
	ID     string  `json:"id"`
	URL    string  `json:"url"`
	Width  float64 `json:"width"`
	Height float64 `json:"height"`
	Rects  string  `json:"rects"`
	X      float64 `json:"x"`
	Y      float64 `json:"y"`
	Color  string  `json:"color"`
}

// Shell 是页面经 window.mygo 调用的唯一壳服务入口；消息协议与 C# 壳的 window-* / mod-window-* 保持一致。
type Shell struct {
	app *appState
}

func (s *Shell) Post(ctx context.Context, raw string) {
	var msg shellMessage
	if err := json.Unmarshal([]byte(raw), &msg); err != nil {
		return
	}
	s.app.handleShellMessage(mygo.CallerWindow(ctx), &msg)
}

func (a *appState) handleShellMessage(win *mygo.Window, msg *shellMessage) {
	if win == nil {
		return
	}
	switch msg.Type {
	case "window-minimize":
		win.Minimize()
	case "window-toggle-maximize":
		win.ToggleMaximize()
		a.emitWindowState(win)
	case "window-close":
		win.Close()
	case "window-state-query":
		a.emitWindowState(win)
	case "window-theme-bg":
		if c := normalizeBackgroundColor(msg.Color); c != "" && !win.IsDestroyed() {
			_ = win.SetBackgroundColor(c)
		}
	case "window-restore-drag-start":
		a.beginRestoreDrag(win, msg.X, msg.Y)
	case "window-restore-drag-move":
		a.moveRestoreDrag(win, msg.X, msg.Y)
	case "window-restore-drag-end":
		a.endRestoreDrag()
	case "mod-window-open":
		a.openModWindow(msg)
	case "mod-window-close":
		a.closeModWindow(win, msg.ID)
	case "mod-window-focus-main":
		a.showMain()
	case "mod-window-move-start":
		if m := a.modForWindow(win); m != nil {
			x, y := m.win.Position()
			m.dragging = true
			m.startX = x
			m.startY = y
		}
	case "mod-window-move":
		if m := a.modForWindow(win); m != nil && m.dragging {
			m.win.SetPosition(m.startX+int(math.Round(msg.X)), m.startY+int(math.Round(msg.Y)))
		}
	case "mod-window-move-end":
		if m := a.modForWindow(win); m != nil {
			m.dragging = false
		}
	case "mod-window-hit":
		if m := a.modForWindow(win); m != nil {
			applyInputRegion(m.win, msg.Rects)
		}
	}
}

func (a *appState) modForWindow(win *mygo.Window) *modWindow {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.modByWin[win]
}

// beginRestoreDrag 把最大化窗口按鼠标在标题栏宽度里的相对位置还原成普通窗口，
// 之后的 move 消息按指针位移继续挪窗（MyGo 的 Windows 原生拖动区在最大化时不还原窗口）。
func (a *appState) beginRestoreDrag(win *mygo.Window, cx, cy float64) {
	if win == nil || win.IsDestroyed() || !win.IsMaximized() {
		return
	}
	a.mu.Lock()
	b := a.mainBounds
	have := a.haveMainBounds && b.Width > 0 && b.Height > 0
	minW, minH := a.minW, a.minH
	a.mu.Unlock()
	w, h := defaultMainWidth, defaultMainHeight
	if have {
		w, h = b.Width, b.Height
	}
	if minW > 0 && w < minW {
		w = minW
	}
	if minH > 0 && h < minH {
		h = minH
	}
	mb := win.Bounds()
	ratio := 0.5
	if mb.Width > 0 {
		ratio = (cx - float64(mb.X)) / float64(mb.Width)
	}
	if ratio < 0.05 {
		ratio = 0.05
	} else if ratio > 0.95 {
		ratio = 0.95
	}
	x := int(math.Round(cx - float64(w)*ratio))
	y := int(math.Round(cy - 16))
	win.Unmaximize()
	win.SetBounds(mygo.Rectangle{X: x, Y: y, Width: w, Height: h})
	a.mu.Lock()
	a.dragActive = true
	a.dragWin = win
	a.dragStartCursorX = int(math.Round(cx))
	a.dragStartCursorY = int(math.Round(cy))
	a.dragStartX = x
	a.dragStartY = y
	a.mu.Unlock()
}

func (a *appState) moveRestoreDrag(win *mygo.Window, cx, cy float64) {
	a.mu.Lock()
	if !a.dragActive || a.dragWin != win {
		a.mu.Unlock()
		return
	}
	x := a.dragStartX + int(math.Round(cx)) - a.dragStartCursorX
	y := a.dragStartY + int(math.Round(cy)) - a.dragStartCursorY
	a.mu.Unlock()
	win.SetPosition(x, y)
}

func (a *appState) endRestoreDrag() {
	a.mu.Lock()
	a.dragActive = false
	a.dragWin = nil
	a.mu.Unlock()
}

func (a *appState) closeModWindow(win *mygo.Window, id string) {
	id = strings.TrimSpace(id)
	var mod *modWindow
	if id != "" {
		a.mu.Lock()
		mod = a.mods[id]
		a.mu.Unlock()
	} else {
		mod = a.modForWindow(win)
	}
	if mod != nil && !mod.win.IsDestroyed() {
		mod.win.Close()
	}
}

func (a *appState) openModWindow(msg *shellMessage) {
	id := strings.TrimSpace(msg.ID)
	if id == "" {
		return
	}
	rawURL, ok := a.resolveModURL(msg.URL)
	if !ok {
		return
	}
	w := int(math.Round(msg.Width))
	if w < 80 {
		w = 300
	}
	h := int(math.Round(msg.Height))
	if h < 80 {
		h = 400
	}

	a.mu.Lock()
	old := a.mods[id]
	if old != nil {
		old.silent = true
		delete(a.mods, id)
		delete(a.modByWin, old.win)
	}
	a.mu.Unlock()
	if old != nil && old.win != nil && !old.win.IsDestroyed() {
		old.win.Close()
	}

	area := mygo.Screen.PrimaryDisplay().WorkArea
	x := area.X + area.Width - w - 24
	y := area.Y + area.Height - h - 24
	if x < area.X {
		x = area.X
	}
	if y < area.Y {
		y = area.Y
	}
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:           a.paths.config.AppName + " · " + id,
		URL:             rawURL,
		Width:           w,
		Height:          h,
		X:               x,
		Y:               y,
		MinWidth:        80,
		MinHeight:       80,
		Frameless:       true,
		Transparent:     true,
		AlwaysOnTop:     true,
		SkipTaskbar:     true,
		DisableResize:   true,
		DisableMinimize: true,
		DisableMaximize: true,
		DisableShadow:   true,
		StateKey:        "mod-window-" + id,
		Page: mygo.PageOptions{
			TrustedOrigins: a.trustedOrigins(),
			PreloadScript:  preloadScript,
		},
	})
	if len(a.iconPNG) > 0 {
		_ = win.SetIcon(a.iconPNG)
	}
	win.Page().OnContextMenu(func(e *mygo.ContextMenuEvent) { e.PreventDefault() })
	mod := &modWindow{win: win, id: id, stop: make(chan struct{})}
	a.mu.Lock()
	a.mods[id] = mod
	a.modByWin[win] = mod
	a.mu.Unlock()

	win.OnClosed(func() {
		a.mu.Lock()
		cur := a.modByWin[win]
		delete(a.modByWin, win)
		silent := cur != nil && cur.silent
		if cur != nil && a.mods[cur.id] == cur {
			delete(a.mods, cur.id)
		}
		mainWin := a.mainWin
		a.mu.Unlock()
		if cur != nil && cur.stop != nil {
			cur.stopOnce.Do(func() { close(cur.stop) })
		}
		if cur != nil && !silent && mainWin != nil && !mainWin.IsDestroyed() {
			_ = shellEvent.Emit(mainWin, shellEventPayload{Type: "mod-window-closed", ID: cur.id})
		}
	})
	go a.followCursor(mod)
}

// followCursor 把系统光标按窗口内坐标推给透明窗：命中区域外的鼠标会穿透到桌面，
// 页面收不到 pointermove，只有壳主动轮询才能让模型跟随整个屏幕的光标。
func (a *appState) followCursor(m *modWindow) {
	ticker := time.NewTicker(80 * time.Millisecond)
	defer ticker.Stop()
	haveLast := false
	var lastX, lastY int
	for {
		select {
		case <-m.stop:
			return
		case <-ticker.C:
			if m.win.IsDestroyed() || !m.win.IsVisible() {
				continue
			}
			pt := mygo.Screen.CursorScreenPoint()
			wx, wy := m.win.Position()
			x := pt.X - wx
			y := pt.Y - wy
			if haveLast && x == lastX && y == lastY {
				continue
			}
			haveLast, lastX, lastY = true, x, y
			_ = shellEvent.Emit(m.win, shellEventPayload{Type: "mod-window-cursor", X: float64(x), Y: float64(y)})
		}
	}
}

func (a *appState) resolveModURL(raw string) (string, bool) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", false
	}
	if strings.HasPrefix(raw, "/") {
		raw = a.origin + raw
	}
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "http" {
		return "", false
	}
	host := u.Hostname()
	if host != "127.0.0.1" && host != "localhost" && host != "::1" {
		return "", false
	}
	if u.Port() != strconv.Itoa(a.paths.config.Port) {
		return "", false
	}
	return raw, true
}

func applyInputRegion(win *mygo.Window, raw string) {
	var rows [][]float64
	if err := json.Unmarshal([]byte(raw), &rows); err != nil {
		return
	}
	rects := make([]mygo.Rectangle, 0, len(rows))
	for _, r := range rows {
		if len(r) != 4 {
			continue
		}
		rect := mygo.Rectangle{
			X:      int(math.Round(r[0])),
			Y:      int(math.Round(r[1])),
			Width:  int(math.Round(r[2])),
			Height: int(math.Round(r[3])),
		}
		if rect.Width <= 0 || rect.Height <= 0 {
			continue
		}
		rects = append(rects, rect)
	}
	win.SetInputRegion(rects)
}

func normalizeBackgroundColor(raw string) string {
	s := strings.TrimSpace(raw)
	if len(s) == 7 || len(s) == 9 {
		if s[0] == '#' && isHex(s[1:]) {
			return s
		}
	}
	if strings.HasPrefix(s, "rgb(") && strings.HasSuffix(s, ")") {
		parts := strings.Split(s[4:len(s)-1], ",")
		if len(parts) == 3 {
			ok := true
			for _, p := range parts {
				n, err := strconv.Atoi(strings.TrimSpace(p))
				if err != nil || n < 0 || n > 255 {
					ok = false
					break
				}
			}
			if ok {
				return s
			}
		}
	}
	return ""
}

func isHex(s string) bool {
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') && (c < 'A' || c > 'F') {
			return false
		}
	}
	return len(s) > 0
}

func isHTTPURL(raw string) bool {
	u, err := url.Parse(raw)
	return err == nil && (u.Scheme == "http" || u.Scheme == "https")
}

func isLocalURL(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
		return false
	}
	h := u.Hostname()
	return h == "127.0.0.1" || h == "localhost" || h == "::1"
}

func isInternalURL(raw string) bool {
	return strings.HasPrefix(raw, "about:") || strings.HasPrefix(raw, "data:")
}
