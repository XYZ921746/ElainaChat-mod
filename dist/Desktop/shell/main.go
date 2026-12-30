// elaina-shell 是 ElainaChat Mod 的跨平台桌面壳（MyGo + 系统 WebView）：
// 拉起随包的 Go 服务端、探测实例、打开主窗口，并提供托盘、单实例与桌面置顶窗。
package main

import (
	_ "embed"
	"fmt"
	"os"
	"sync"

	"github.com/egoist/mygo"
)

//go:embed preload.js
var preloadScript string

const loadingHTML = `<!doctype html>
<html lang="zh-CN"><head><meta charset="utf-8"><title>启动中</title>
<style>
  body{font-family:"Segoe UI",system-ui,sans-serif;height:100vh;margin:0;display:flex;
       align-items:center;justify-content:center;background:linear-gradient(135deg,#4f7cf0,#7a4ff0)}
  .card{color:#fff;text-align:center}
  h1{font-size:26px;font-weight:600;margin:0 0 18px}
  .dot{width:10px;height:10px;border-radius:50%;background:#fff;display:inline-block;
       margin:0 5px;animation:b 1.2s infinite ease-in-out}
  .d2{animation-delay:.15s}.d3{animation-delay:.3s}
  @keyframes b{0%,80%,100%{opacity:.25;transform:scale(.8)}40%{opacity:1;transform:scale(1)}}
  p{font-size:13px;opacity:.8}
</style></head>
<body><div class="card">
  <h1>ElainaChat</h1>
  <span class="dot"></span><span class="dot d2"></span><span class="dot d3"></span>
  <p>正在启动本地服务，请稍候…</p>
</div></body></html>`

// 最小尺寸与启动窗口一致（1152×720），窗口缩不窄也缩不矮；工作区更小的屏幕按工作区收一点，
// 避免最小尺寸把窗口撑出屏幕。
const (
	defaultMainWidth  = 1152
	defaultMainHeight = 720
)

func mainMinSize() (int, int) {
	w, h := defaultMainWidth, defaultMainHeight
	if area := mygo.Screen.PrimaryDisplay().WorkArea; area.Width > 0 && area.Height > 0 {
		if maxW := area.Width - 64; maxW > 0 && w > maxW {
			w = maxW
		}
		if maxH := area.Height - 64; maxH > 0 && h > maxH {
			h = maxH
		}
	}
	return w, h
}

type modWindow struct {
	win      *mygo.Window
	id       string
	silent   bool
	dragging bool
	startX   int
	startY   int
	stop     chan struct{}
	stopOnce sync.Once
}

type appState struct {
	paths    shellPaths
	origin   string
	iconPNG  []byte
	instance string

	mu               sync.Mutex
	minW             int
	minH             int
	mainWin          *mygo.Window
	mainBounds       mygo.Rectangle
	haveMainBounds   bool
	dragActive       bool
	dragWin          *mygo.Window
	dragStartCursorX int
	dragStartCursorY int
	dragStartX       int
	dragStartY       int
	srv              *serverProc
	tray             *mygo.Tray
	mods             map[string]*modWindow
	modByWin         map[*mygo.Window]*modWindow
}

func newAppState(paths shellPaths) *appState {
	return &appState{
		paths:    paths,
		origin:   fmt.Sprintf("http://127.0.0.1:%d", paths.config.Port),
		iconPNG:  loadIconPNG(paths.appDir, paths.baseDir, paths.config.Icon),
		instance: newInstanceToken(),
		mods:     make(map[string]*modWindow),
		modByWin: make(map[*mygo.Window]*modWindow),
	}
}

func (a *appState) trustedOrigins() []string {
	return []string{
		a.origin,
		fmt.Sprintf("http://localhost:%d", a.paths.config.Port),
	}
}

func main() {
	paths, err := loadPaths()
	if err != nil {
		fmt.Fprintln(os.Stderr, "elaina-shell:", err)
		os.Exit(1)
	}
	mygo.App.SetName(paths.config.AppName)
	if !mygo.App.RequestSingleInstanceLock() {
		return
	}
	app := newAppState(paths)
	mygo.App.OnSecondInstance(func(args []string, workingDir string) { app.showMain() })
	mygo.App.OnActivate(func(hasVisibleWindows bool) {
		if !hasVisibleWindows {
			app.showMain()
		}
	})
	mygo.BindAs("Shell", &Shell{app: app})
	mygo.App.WhenReady(func() { app.onReady() })
	if err := mygo.App.Run(); err != nil {
		fmt.Fprintln(os.Stderr, "elaina-shell:", err)
	}
	app.shutdown()
}

func (a *appState) onReady() {
	// 端口上已有另一套壳（目前主要是 Windows 旧 C# 壳）在跑：唤出它的窗口后直接退出，
	// 不启动第二个服务端、也不弹启动失败框。
	if probeExistingApp(a.paths.config.Port, a.paths.config.ProbePath) && wakeOtherShell() {
		mygo.App.Quit()
		return
	}
	a.mu.Lock()
	a.minW, a.minH = mainMinSize()
	a.mu.Unlock()
	win := a.createMainWindow()
	a.mu.Lock()
	a.mainWin = win
	a.mu.Unlock()
	a.buildTray()
	go a.startup(win)
}

func (a *appState) createMainWindow() *mygo.Window {
	win := mygo.NewWindow(mygo.WindowOptions{
		Title:             a.paths.config.AppName,
		Width:             defaultMainWidth,
		Height:            defaultMainHeight,
		MinWidth:          a.minW,
		MinHeight:         a.minH,
		StateKey:          "main",
		TitleBarStyle:     mygo.TitleBarHidden,
		HideWindowButtons: true,
		BackgroundColor:   "#f4eee1",
		Page: mygo.PageOptions{
			TrustedOrigins: a.trustedOrigins(),
			PreloadScript:  preloadScript,
		},
	})
	if len(a.iconPNG) > 0 {
		_ = win.SetIcon(a.iconPNG)
	}
	if b := win.Bounds(); b.Width < a.minW || b.Height < a.minH {
		if b.Width < a.minW {
			b.Width = a.minW
		}
		if b.Height < a.minH {
			b.Height = a.minH
		}
		win.SetBounds(b)
	}
	// 屏蔽 WebView2 默认右键菜单（刷新、检查等）；页面自身 contextmenu 拦截优先，页面菜单照常弹出。
	win.Page().OnContextMenu(func(e *mygo.ContextMenuEvent) { e.PreventDefault() })
	win.OnClose(func(e *mygo.CloseEvent) {
		if e.Quitting {
			return
		}
		a.mu.Lock()
		hasTray := a.tray != nil
		a.mu.Unlock()
		// 与 Windows 壳既有行为一致：关窗只收进托盘，真正退出走托盘菜单。
		// 托盘没建起来时放行关闭，避免窗口藏起来后没有入口再唤出。
		if !hasTray {
			return
		}
		e.PreventDefault()
		win.Hide()
	})
	notify := func() { a.emitWindowState(win) }
	win.OnMaximize(notify)
	win.OnUnmaximize(notify)
	win.OnRestore(notify)
	remember := func() { a.rememberMainBounds(win) }
	win.OnResize(remember)
	win.OnMove(remember)
	win.OnClosed(func() {
		a.mu.Lock()
		if a.mainWin == win {
			a.mainWin = nil
		}
		a.mu.Unlock()
	})
	win.Page().OnWillNavigate(func(e *mygo.NavigateEvent) {
		if isLocalURL(e.URL) || isInternalURL(e.URL) {
			return
		}
		e.PreventDefault()
		if isHTTPURL(e.URL) {
			u := e.URL
			go func() { _ = mygo.Shell.OpenExternal(u) }()
		}
	})
	win.Page().SetWindowOpenHandler(func(req mygo.WindowOpenRequest) *mygo.WindowOptions {
		if isLocalURL(req.URL) {
			_ = win.Page().LoadURL(req.URL)
			return nil
		}
		if isHTTPURL(req.URL) {
			u := req.URL
			go func() { _ = mygo.Shell.OpenExternal(u) }()
		}
		return nil
	})
	win.Page().LoadHTML(loadingHTML, "")
	a.rememberMainBounds(win)
	return win
}

func (a *appState) startup(win *mygo.Window) {
	p, err := startServer(a.paths, a.paths.config.Port, a.instance)
	if err != nil {
		if a.handOffToExistingShell() {
			return
		}
		a.failStartup(err.Error())
		return
	}
	a.mu.Lock()
	a.srv = p
	a.mu.Unlock()
	if err := waitForServer(p, a.paths.config.Port, a.paths.config.ProbePath, a.instance, serverWaitTimeout); err != nil {
		if a.handOffToExistingShell() {
			return
		}
		a.failStartup(err.Error() + "\r\n\r\n—— 日志尾部 ——\r\n" + p.tailString())
		return
	}
	win.SetTitle(a.paths.config.AppName)
	if err := win.Page().LoadURL(a.origin + "/"); err != nil {
		a.failStartup("打开界面失败：" + err.Error())
	}
}

// handOffToExistingShell 处理启动竞态：探测时端口还空，服务端起来时已被另一套壳占住。
// 唤出已有窗口并退出本进程，避免给用户一个「启动失败」框。
func (a *appState) handOffToExistingShell() bool {
	if !probeExistingApp(a.paths.config.Port, a.paths.config.ProbePath) || !wakeOtherShell() {
		return false
	}
	mygo.App.Quit()
	return true
}

func (a *appState) failStartup(detail string) {
	mygo.Dialog.Error(a.paths.config.AppName, "启动服务失败：\r\n"+detail)
	mygo.App.Quit()
}

func (a *appState) buildTray() {
	if len(a.iconPNG) == 0 {
		return
	}
	menu := mygo.NewMenu([]*mygo.MenuItem{
		{
			ID:    "show",
			Label: "显示 " + a.paths.config.AppName,
			Click: func(*mygo.MenuItem, *mygo.Window) { a.showMain() },
		},
		mygo.Separator(),
		{
			ID:    "quit",
			Label: "退出",
			Click: func(*mygo.MenuItem, *mygo.Window) { mygo.App.Quit() },
		},
	})
	// 不指定 TrayOptions.ID：Windows 会给图标一个默认顺序编号（本应用只有这一个托盘图标，编号稳定），
	// 指定 ID 会换成高位哈希编号，Windows 11 托盘会把新图标排到最前面而不是末尾。
	tray, err := mygo.NewTray(mygo.TrayOptions{
		Icon:    a.iconPNG,
		ToolTip: a.paths.config.AppName,
	})
	if err != nil {
		return
	}
	// 左键直接唤出主窗口；右键才弹菜单。菜单只在右键弹出期间挂到托盘上，
	// 避免「有菜单时左键只会弹菜单」。
	tray.OnClick(func() { a.showMain() })
	tray.OnRightClick(func() {
		tray.SetMenu(menu)
		tray.PopUpMenu()
		tray.SetMenu(nil)
	})
	a.mu.Lock()
	a.tray = tray
	a.mu.Unlock()
}

func (a *appState) showMain() {
	a.mu.Lock()
	win := a.mainWin
	a.mu.Unlock()
	if win == nil || win.IsDestroyed() {
		return
	}
	if win.IsMinimized() {
		win.Restore()
	}
	win.Show()
	win.Focus()
}

func (a *appState) shutdown() {
	a.mu.Lock()
	p := a.srv
	tray := a.tray
	a.tray = nil
	a.mu.Unlock()
	if tray != nil {
		tray.Destroy()
	}
	if p != nil {
		p.stop()
	}
}

func (a *appState) emitWindowState(win *mygo.Window) {
	if win == nil || win.IsDestroyed() {
		return
	}
	max := win.IsMaximized()
	_ = shellEvent.Emit(win, shellEventPayload{Type: "window-state", Maximized: &max})
}

// rememberMainBounds 记住普通状态下的窗口位置与尺寸：最大化拖动还原时按这个尺寸放回，
// 与系统标题栏拖动最大化窗口的表现一致。
func (a *appState) rememberMainBounds(win *mygo.Window) {
	if win == nil || win.IsDestroyed() || win.IsMaximized() || win.IsMinimized() {
		return
	}
	b := win.Bounds()
	if b.Width <= 0 || b.Height <= 0 {
		return
	}
	a.mu.Lock()
	a.mainBounds = b
	a.haveMainBounds = true
	a.mu.Unlock()
}
