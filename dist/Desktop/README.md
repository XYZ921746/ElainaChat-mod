# dist/Desktop —— 跨平台桌面壳（MyGo）

`shell/` 是 ElainaChat Mod 的跨平台桌面壳源码（Go + MyGo，系统 WebView），
面向 Windows / macOS / Linux：拉起随包 Go 服务端并打开本机页面。

## 目录内容

```text
dist/Desktop/
├─ shell/                  # Go 壳源码与 go.mod / go.sum —— 入库
│  ├─ main.go              # 应用生命周期、主窗口、托盘、单实例、服务拉起
│  ├─ shell.go             # Shell.Post 协议：窗口控制与 mod 透明置顶窗
│  ├─ server.go            # 服务端子进程、实例探活、日志
│  ├─ config.go            # shell.json 解析
│  ├─ preload.js           # 页面预注入：模组页 chrome.webview 对象消息转 Shell.Post
│  ├─ icon.go              # 托盘 / 窗口 PNG 图标
│  └─ guard_*.go           # Windows kill-on-close 作业对象 / 其他平台空实现
└─ README.md               # 本文件 —— 入库
```

## 运行前提

- 编译需 Go 1.27.3+；纯 Go 无 cgo，可从任意平台交叉编译三个桌面平台。
- 随包 Go 服务端：`server/elaina-server.exe`（Windows）或 `server/elaina-server`（macOS / Linux）。
- 系统 WebView：Windows 需 WebView2 Runtime；macOS 用系统 WKWebView；Linux 需 GTK 4.14+ 与
  WebKitGTK 6.0（Debian/Ubuntu 可装 `libwebkitgtk-6.0-4`）。
- 便携布局与 Windows 包一致：壳可执行文件 + `shell.json` + `server/` + `app/`
  （`app/` 内含 `web/`、`skills/` 等）。`shell.json` 字段：`appName` / `entry` / `port` /
  `probePath` / `icon`；非 Windows 包可以把 `entry` 写成不带 `.exe` 的 `server/elaina-server`，
  写成 `server\elaina-server.exe` 时壳会自动回退尝试无后缀文件。

## 编译

构建产物按 `AGENTS.md` D23 留在仓库外（任选目录）：

```sh
cd dist/Desktop/shell
go mod download
# Windows 必须带 -H=windowsgui：不加会按控制台子系统启动，打开应用时多出一个黑窗
go build -trimpath -ldflags "-s -w -H=windowsgui" -o <仓库外路径>/elaina-shell.exe .
```

Windows 发布时可以对壳 exe 也做 UPX 压缩（实测 8.9 MB → 3.1 MB，`upx -t` 通过后可直接启动；服务端二进制按发布要求必须 UPX）：

```sh
upx --best <仓库外路径>/elaina-shell.exe
upx -t <仓库外路径>/elaina-shell.exe
```

交叉编译：

```sh
GOOS=linux  GOARCH=amd64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o <仓库外路径>/elaina-shell-linux-amd64 .
GOOS=darwin GOARCH=arm64 CGO_ENABLED=0 go build -trimpath -ldflags "-s -w" -o <仓库外路径>/elaina-shell-darwin-arm64 .
```

## 行为要点

- 启动：读 exe 同目录的 `shell.json`，以该端口拉起服务端子进程，探测 `/api/server-info`
  并核对本次生成的 `ELAINA_SHELL_INSTANCE`；失败弹原生错误框并退出。服务端输出写进
  `app/logs/server.log`。
- 主窗口：`TitleBarHidden` + `HideWindowButtons`，页面铺满且无系统标题栏；顶栏与侧栏标题区是
  拖拽区（`--app-region: drag`）、双击切换最大化，边缘缩放由系统提供；最小化 / 最大化·还原 / 关闭
  走页面顶栏控件（`window-*` 消息，契约见 `开发文档.md` A30）。顶栏卷起后保留一条 16px 透明拖拽条；
  最大化时拖动顶栏会先按鼠标位置还原窗口再跟随移动。最小尺寸与启动窗口一致（1152×720px，小屏
  按工作区收一点），窗口缩不窄也缩不矮；宽度始终高于前端 980px 的手机版断点。
- 右键菜单：主窗口与插件透明窗屏蔽 WebView2 默认右键菜单（刷新 / 检查等）；页面自身的
  `contextmenu` 菜单照常弹出。
- 关闭主窗口 = 收进托盘（左键托盘图标直接唤出主窗口，右键菜单有「显示」/「退出」）；托盘未建立时
  关闭直接退出，避免窗口藏起来后没有入口再唤出。
- 单实例：重复启动唤出已有窗口。
- 数据：`app/data/`；窗口位置/大小由 MyGo `StateKey` 记在用户数据目录。
- 插件透明置顶窗：`host.desktopWindow` 的 `mod-window-*` 协议由本壳实现（透明、无边框、
  置顶、跳过任务栏、按页面矩形 `SetInputRegion` 点击穿透、`BroadcastChannel` 同源互通）。
  透明窗每 80ms 轮询系统光标坐标，坐标变化时以 `mod-window-cursor` 事件推给页面，供桌宠在
  鼠标位于透明区域外时仍能跟随整个屏幕的光标。

## 与 Windows C# 壳的关系

`dist/Windows/shell/` 的 C# 壳保留作 Windows 现有分发方式；本目录是跨平台壳。两者共用同一份
页面协议与 `web/` 前端：`core.js` 的 `ElainaRuntime.desktopShell` / `ElainaHost.shellBridge`
同时适配 `chrome.webview`（C# 壳）与 `window.mygo`（本壳），模组页直接调用
`window.chrome.webview.postMessage` 的对象消息由 `shell/preload.js` 转发给 `Shell.Post`。
