//go:build windows

package pcui

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"image"
	"image/jpeg"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"sync"
	"syscall"
	"time"
	"unicode/utf16"
	"unicode/utf8"
	"unsafe"

	"golang.org/x/sys/windows"
	"golang.org/x/text/encoding/simplifiedchinese"
)

var (
	user32  = windows.NewLazySystemDLL("user32.dll")
	gdi32   = windows.NewLazySystemDLL("gdi32.dll")
	shell32 = windows.NewLazySystemDLL("shell32.dll")

	procDC  = user32.NewProc("GetDC")
	procRDC = user32.NewProc("ReleaseDC")
	procGSM = user32.NewProc("GetSystemMetrics")
	procDPI = user32.NewProc("SetProcessDPIAware")
	procFG  = user32.NewProc("GetForegroundWindow")
	procGTT = user32.NewProc("GetWindowTextW")
	procGTTL = user32.NewProc("GetWindowTextLengthW")
	procGWR  = user32.NewProc("GetWindowRect")
	procIWV  = user32.NewProc("IsWindowVisible")
	procII   = user32.NewProc("IsIconic")
	procEW   = user32.NewProc("EnumWindows")
	procGWTP = user32.NewProc("GetWindowThreadProcessId")
	procSCP  = user32.NewProc("SetCursorPos")
	procSI   = user32.NewProc("SendInput")
	procVKS  = user32.NewProc("VkKeyScanW")
	procPM   = user32.NewProc("PostMessageW")
	procSFG  = user32.NewProc("SetForegroundWindow")
	procSW   = user32.NewProc("ShowWindow")
	procCTS  = user32.NewProc("ClientToScreen")
	procATI  = user32.NewProc("AttachThreadInput")
	procFOC  = user32.NewProc("GetFocus")

	procCD  = gdi32.NewProc("CreateCompatibleDC")
	procCDS = gdi32.NewProc("CreateDIBSection")
	procSO  = gdi32.NewProc("SelectObject")
	procBB  = gdi32.NewProc("BitBlt")
	procGF  = gdi32.NewProc("GdiFlush")
	procDO  = gdi32.NewProc("DeleteObject")
	procDDC = gdi32.NewProc("DeleteDC")

	procSHE = shell32.NewProc("ShellExecuteW")
)

var dpiOnce sync.Once

// ensureDPIAware 让进程按物理像素工作：不感知 DPI 时 GetSystemMetrics 返回缩放尺寸，
// 截图与 SetCursorPos 会各自经过一层虚拟化。
func ensureDPIAware() {
	dpiOnce.Do(func() { procDPI.Call() })
}

type rect struct {
	Left, Top, Right, Bottom int32
}

type winPoint struct {
	X, Y int32
}

type bitmapInfoHeader struct {
	biSize          uint32
	biWidth         int32
	biHeight        int32
	biPlanes        uint16
	biBitCount      uint16
	biCompression   uint32
	biSizeImage     uint32
	biXPelsPerMeter int32
	biYPelsPerMeter int32
	biClrUsed       uint32
	biClrImportant  uint32
}

type mouseInput struct {
	dx          int32
	dy          int32
	mouseData   uint32
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

type keybdInput struct {
	wVk         uint16
	wScan       uint16
	dwFlags     uint32
	time        uint32
	dwExtraInfo uintptr
}

// input 对应 Win32 INPUT：DWORD type + 联合体（mouseInput 最大）。64 位下 Go 会把 mi 对齐到 8 字节偏移，
// 32 位下不加填充，两种布局都与系统一致。
type input struct {
	typ uint32
	mi  mouseInput
}

const (
	inputMouse = 0
	inputKey   = 1

	mouseLeftDown   = 0x0002
	mouseLeftUp     = 0x0004
	mouseRightDown  = 0x0008
	mouseRightUp    = 0x0010
	mouseMiddleDown = 0x0020
	mouseMiddleUp   = 0x0040
	mouseWheel      = 0x0800

	keyUp      = 0x0002
	keyUnicode = 0x0004
	keyExtend  = 0x0001

	// 窗口消息：鼠标与键盘（WM_MOUSEFIRST 起与 WM_KEYFIRST 起的经典编号）
	wmKeyDown  = 0x0100
	wmKeyUp    = 0x0101
	wmChar     = 0x0102
	wmMouseMov = 0x0200
	wmLButDown = 0x0201
	wmLButUp   = 0x0202
	wmRButDown = 0x0204
	wmRButUp   = 0x0205
	wmMButDown = 0x0206
	wmMButUp   = 0x0207

	mkLButDown = 0x0001
	mkRButDown = 0x0002
	mkMButDown = 0x0004
)

func mouseEvent(flags uint32, dx, dy int32, data uint32) input {
	return input{typ: inputMouse, mi: mouseInput{dx: dx, dy: dy, mouseData: data, dwFlags: flags}}
}

func keyEvent(vk, scan uint16, flags uint32) input {
	in := input{typ: inputKey}
	ki := (*keybdInput)(unsafe.Pointer(&in.mi))
	*ki = keybdInput{wVk: vk, wScan: scan, dwFlags: flags}
	return in
}

func sendInputs(events []input) error {
	if len(events) == 0 {
		return nil
	}
	r, _, callErr := procSI.Call(
		uintptr(len(events)),
		uintptr(unsafe.Pointer(&events[0])),
		unsafe.Sizeof(events[0]),
	)
	if r == 0 {
		if callErr != nil {
			return fmt.Errorf("SendInput 失败（可能被锁屏或安全桌面拦截）：%v", callErr)
		}
		return errors.New("SendInput 失败（可能被锁屏或安全桌面拦截）")
	}
	return nil
}

func screenSize() (int, int, error) {
	ensureDPIAware()
	w, _, _ := procGSM.Call(0) // SM_CXSCREEN
	h, _, _ := procGSM.Call(1) // SM_CYSCREEN
	if int(w) <= 0 || int(h) <= 0 {
		return 0, 0, errors.New("读不到屏幕尺寸")
	}
	return int(w), int(h), nil
}

func windowID(hwnd uintptr) string {
	return "w:" + fmt.Sprintf("%x", hwnd)
}

func parseWindowID(id string) (uintptr, error) {
	id = strings.TrimSpace(id)
	if strings.HasPrefix(id, "w:") {
		id = id[2:]
	}
	if id == "" {
		return 0, errors.New("窗口 id 为空")
	}
	var n uintptr
	for _, ch := range []rune(strings.ToLower(id)) {
		var d uintptr
		switch {
		case ch >= '0' && ch <= '9':
			d = uintptr(ch - '0')
		case ch >= 'a' && ch <= 'f':
			d = uintptr(ch - 'a' + 10)
		default:
			return 0, fmt.Errorf("窗口 id 不合法：%s", id)
		}
		n = n*16 + d
	}
	if n == 0 {
		return 0, errors.New("窗口 id 不合法")
	}
	return n, nil
}

func windowTitle(hwnd uintptr) string {
	n, _, _ := procGTTL.Call(hwnd)
	if int(n) <= 0 {
		return ""
	}
	buf := make([]uint16, int(n)+1)
	procGTT.Call(hwnd, uintptr(unsafe.Pointer(&buf[0])), uintptr(len(buf)))
	return strings.TrimSpace(windows.UTF16ToString(buf))
}

func processName(pid uint32) string {
	if pid == 0 {
		return ""
	}
	h, err := windows.OpenProcess(windows.PROCESS_QUERY_LIMITED_INFORMATION, false, pid)
	if err != nil {
		return ""
	}
	defer windows.CloseHandle(h)
	buf := make([]uint16, 260)
	size := uint32(len(buf))
	if err := windows.QueryFullProcessImageName(h, 0, &buf[0], &size); err != nil {
		return ""
	}
	return filepath.Base(windows.UTF16ToString(buf[:size]))
}

func windowRect(hwnd uintptr) (rect, error) {
	var rc rect
	if r, _, _ := procGWR.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return rc, errors.New("拿不到窗口位置（窗口可能已经关闭）")
	}
	return rc, nil
}

func windowApp(hwnd uintptr) string {
	var pid uint32
	procGWTP.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return processName(pid)
}

func windowPid(hwnd uintptr) uint32 {
	var pid uint32
	procGWTP.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	return pid
}

func platformScreenSize() (int, int, error) {
	return screenSize()
}

func foregroundInfo() (title, app string) {
	hwnd, _, _ := procFG.Call()
	if hwnd == 0 {
		return "", ""
	}
	return windowTitle(hwnd), windowApp(hwnd)
}

func platformStatus() (string, error) {
	w, h, err := screenSize()
	if err != nil {
		return "", err
	}
	title, app := foregroundInfo()
	if title == "" {
		title = "（无标题或桌面）"
	}
	if app == "" {
		app = "未知程序"
	}
	return fmt.Sprintf("屏幕：%d×%d 像素（主屏）\n前台窗口：%s\n前台应用：%s\n输入默认走窗口消息投递（不改前台）；系统键鼠输入需要目标窗口在前台。",
		w, h, title, app), nil
}

var (
	enumMu     sync.Mutex
	enumResult []WindowInfo
)

var enumWindowsCB = syscall.NewCallback(func(hwnd uintptr, _ uintptr) uintptr {
	visible, _, _ := procIWV.Call(hwnd)
	if visible == 0 {
		return 1
	}
	title := windowTitle(hwnd)
	if title == "" {
		return 1
	}
	var rc rect
	if r, _, _ := procGWR.Call(hwnd, uintptr(unsafe.Pointer(&rc))); r == 0 {
		return 1
	}
	width := int(rc.Right - rc.Left)
	height := int(rc.Bottom - rc.Top)
	if width <= 0 || height <= 0 {
		return 1
	}
	fg, _, _ := procFG.Call()
	pid := windowPid(hwnd)
	minimized, _, _ := procII.Call(hwnd)
	enumResult = append(enumResult, WindowInfo{
		ID:         windowID(hwnd),
		Title:      title,
		App:        processName(pid),
		X:          int(rc.Left),
		Y:          int(rc.Top),
		Width:      width,
		Height:     height,
		Foreground: hwnd == fg,
		Minimized:  minimized != 0,
	})
	return 1
})

func platformWindows() ([]WindowInfo, error) {
	enumMu.Lock()
	defer enumMu.Unlock()
	enumResult = nil
	r, _, callErr := procEW.Call(enumWindowsCB, 0)
	if r == 0 && callErr != nil {
		return nil, callErr
	}
	list := make([]WindowInfo, 0, len(enumResult))
	for _, w := range enumResult {
		if w.Foreground {
			list = append(list, w)
		}
	}
	for _, w := range enumResult {
		if !w.Foreground {
			list = append(list, w)
		}
	}
	if len(list) > 40 {
		list = list[:40]
	}
	return list, nil
}

// platformScreenshot 截取窗口所在的屏幕矩形（窗口需完全在屏幕内）。超过 1600 宽等比缩小。
func platformScreenshot(window string) ([]byte, int, int, int, int, string, error) {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return nil, 0, 0, 0, 0, "", err
	}
	title := windowTitle(hwnd)
	if min, _, _ := procII.Call(hwnd); min != 0 {
		return nil, 0, 0, 0, 0, title, errors.New("窗口已最小化：先「电脑激活」再截图")
	}
	ensureDPIAware()
	screenW, screenH, err := screenSize()
	if err != nil {
		return nil, 0, 0, 0, 0, title, err
	}
	rc, err := windowRect(hwnd)
	if err != nil {
		return nil, 0, 0, 0, 0, title, err
	}
	if rc.Left < 0 || rc.Top < 0 || rc.Right > int32(screenW) || rc.Bottom > int32(screenH) {
		return nil, 0, 0, 0, 0, title, errors.New("窗口部分在屏幕外：先「电脑激活」把窗口带回屏幕内")
	}
	winW := int(rc.Right - rc.Left)
	winH := int(rc.Bottom - rc.Top)
	if winW <= 0 || winH <= 0 || winW > 6000 || winH > 4000 {
		return nil, 0, 0, 0, 0, title, errors.New("窗口尺寸不合法")
	}
	screenDC, _, _ := procDC.Call(0)
	if screenDC == 0 {
		return nil, 0, 0, 0, 0, title, errors.New("拿不到屏幕设备上下文")
	}
	defer procRDC.Call(0, screenDC)
	memDC, _, _ := procCD.Call(screenDC)
	if memDC == 0 {
		return nil, 0, 0, 0, 0, title, errors.New("创建内存设备上下文失败")
	}
	defer procDDC.Call(memDC)
	bi := bitmapInfoHeader{
		biSize:        uint32(unsafe.Sizeof(bitmapInfoHeader{})),
		biWidth:       int32(winW),
		biHeight:      -int32(winH),
		biPlanes:      1,
		biBitCount:    32,
		biCompression: 0,
	}
	var bits unsafe.Pointer
	bmp, _, _ := procCDS.Call(screenDC, uintptr(unsafe.Pointer(&bi)), 0, uintptr(unsafe.Pointer(&bits)), 0, 0)
	if bmp == 0 || bits == nil {
		return nil, 0, 0, 0, 0, title, errors.New("创建 DIB 位图失败")
	}
	defer procDO.Call(bmp)
	old, _, _ := procSO.Call(memDC, bmp)
	const srcCopyCapture = 0x00CC0020 | 0x40000000
	r, _, _ := procBB.Call(memDC, 0, 0, uintptr(winW), uintptr(winH), screenDC,
		uintptr(rc.Left), uintptr(rc.Top), srcCopyCapture)
	procSO.Call(memDC, old)
	if r == 0 {
		return nil, 0, 0, 0, 0, title, errors.New("BitBlt 截屏失败")
	}
	procGF.Call()

	src := unsafe.Slice((*byte)(bits), winW*winH*4)
	img := image.NewRGBA(image.Rect(0, 0, winW, winH))
	for i := 0; i < len(src); i += 4 {
		img.Pix[i] = src[i+2]
		img.Pix[i+1] = src[i+1]
		img.Pix[i+2] = src[i]
		img.Pix[i+3] = 255
	}

	const maxWidth = 1600
	out := img
	if winW > maxWidth {
		out = downscale(img, maxWidth)
	}
	var encoded bytes.Buffer
	if err := jpeg.Encode(&encoded, out, &jpeg.Options{Quality: 72}); err != nil {
		return nil, 0, 0, 0, 0, title, fmt.Errorf("编码截图失败：%v", err)
	}
	bounds := out.Bounds()
	return encoded.Bytes(), winW, winH, bounds.Dx(), bounds.Dy(), title, nil
}

// downscale 盒式平均缩放。
func downscale(src *image.RGBA, maxW int) *image.RGBA {
	sw, sh := src.Bounds().Dx(), src.Bounds().Dy()
	dw := maxW
	dh := sh * dw / sw
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	for y := 0; y < dh; y++ {
		sy0 := y * sh / dh
		sy1 := (y + 1) * sh / dh
		if sy1 <= sy0 {
			sy1 = sy0 + 1
		}
		for x := 0; x < dw; x++ {
			sx0 := x * sw / dw
			sx1 := (x + 1) * sw / dw
			if sx1 <= sx0 {
				sx1 = sx0 + 1
			}
			var r, g, b, n uint32
			for sy := sy0; sy < sy1; sy++ {
				row := sy * src.Stride
				for sx := sx0; sx < sx1; sx++ {
					off := row + sx*4
					r += uint32(src.Pix[off])
					g += uint32(src.Pix[off+1])
					b += uint32(src.Pix[off+2])
					n++
				}
			}
			if n == 0 {
				n = 1
			}
			off := y*dst.Stride + x*4
			dst.Pix[off] = uint8(r / n)
			dst.Pix[off+1] = uint8(g / n)
			dst.Pix[off+2] = uint8(b / n)
			dst.Pix[off+3] = 255
		}
	}
	return dst
}

// --- 控件树（UI Automation，经 PowerShell 调 .NET 的 UIAutomation，与 activity 包同一路径） ---

const treeScript = `
$ErrorActionPreference = 'Stop'
try {
    Add-Type -AssemblyName UIAutomationClient, UIAutomationTypes
    $sig = @'
using System;
using System.Runtime.InteropServices;
public class PcuiHwnd {
    public static IntPtr FromHex(string hex) {
        long v = 0;
        for (int i = 0; i < hex.Length; i++) {
            char ch = hex[i];
            int d = 0;
            if (ch >= '0' && ch <= '9') { d = ch - '0'; }
            else if (ch >= 'a' && ch <= 'f') { d = ch - 'a' + 10; }
            else if (ch >= 'A' && ch <= 'F') { d = ch - 'A' + 10; }
            v = v * 16 + d;
        }
        return (IntPtr)v;
    }
}
'@
    if (-not ('PcuiHwnd' -as [type])) { Add-Type -TypeDefinition $sig }
    $hwnd = [PcuiHwnd]::FromHex('__HWND__')
    $root = [System.Windows.Automation.AutomationElement]::FromHandle($hwnd)
    if ($null -eq $root) { Write-Output '__FAIL__FromHandle'; exit 0 }
    $walker = [System.Windows.Automation.TreeWalker]::ControlViewWalker
    $script:count = 0
    $script:maxElems = __MAX_ELEMS__
    $script:maxDepth = __MAX_DEPTH__
    function Walk($el, $depth) {
        if ($null -eq $el -or $depth -gt $script:maxDepth -or $script:count -ge $script:maxElems) { return }
        $cur = $el.Current
        $name = ''
        try { $name = '' + $cur.Name } catch {}
        $name = $name.Trim()
        $line = ''
        try {
            $bb = $cur.BoundingRectangle
            $w0 = $bb.Width
            $h0 = $bb.Height
            $x0 = $bb.X
            $y0 = $bb.Y
            if ($w0 -gt 0 -and $w0 -lt 10000 -and $h0 -gt 0 -and $h0 -lt 10000 -and $x0 -gt -10000 -and $y0 -gt -10000) {
                if ($name.Length -gt 0) {
                    $script:count = $script:count + 1
                    $line = 'E' + $script:count + '|' + $name + '|' + $x0 + ',' + $y0 + ',' + $w0 + ',' + $h0
                }
            }
        } catch {}
        if ($line.Length -gt 0) { Write-Output $line }
        $child = $walker.GetFirstChild($el)
        $n = 0
        while ($null -ne $child -and $n -lt 80 -and $script:count -lt $script:maxElems) {
            Walk $child ($depth + 1)
            $child = $walker.GetNextSibling($child)
            $n++
        }
    }
    Walk $root 0
    Write-Output ('__DONE__' + $script:count)
} catch {
    $msg = '' + $_.Exception.Message
    Write-Output ('__FAIL__' + ($msg -replace '\n', ' ' -replace '|', ' '))
}
`

func decodePowerShellOutput(raw []byte) string {
	text := string(raw)
	if utf8.ValidString(text) && !strings.ContainsRune(text, '\uFFFD') {
		return text
	}
	if decoded, err := simplifiedchinese.GBK.NewDecoder().Bytes(raw); err == nil {
		return string(decoded)
	}
	return text
}

func runPowerShell(script string) string {
	ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "powershell.exe", "-NoProfile", "-NonInteractive", "-Command", script)
	cmd.Env = os.Environ()
	cmd.WaitDelay = 5 * time.Second
	raw, err := cmd.Output()
	if err != nil && len(raw) == 0 {
		return ""
	}
	return decodePowerShellOutput(raw)
}

func platformTree(window string, maxElems, maxDepth int) ([]TreeElem, string, error) {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return nil, "", err
	}
	title := windowTitle(hwnd)
	if title == "" {
		return nil, "", errors.New("窗口不存在或没有标题（可能已关闭）：重新调「电脑窗口列表」")
	}
	script := strings.ReplaceAll(treeScript, "__HWND__", fmt.Sprintf("%x", hwnd))
	script = strings.ReplaceAll(script, "__MAX_ELEMS__", fmt.Sprintf("%d", maxElems))
	script = strings.ReplaceAll(script, "__MAX_DEPTH__", fmt.Sprintf("%d", maxDepth))
	rc, rcErr := windowRect(hwnd)
	if rcErr != nil {
		return nil, title, rcErr
	}
	out := runPowerShell(script)
	if strings.TrimSpace(out) == "" {
		return nil, title, errors.New("PowerShell 无输出（可能被安全策略拦截或 UIAutomation 不可用）")
	}
	elems := make([]TreeElem, 0, 32)
	failed := ""
	for _, line := range strings.Split(out, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "__FAIL__") {
			failed = line[8:]
			continue
		}
		if !strings.HasPrefix(line, "E") {
			continue
		}
		parts := strings.Split(line, "|")
		if len(parts) < 3 {
			continue
		}
		rectParts := strings.Split(parts[2], ",")
		if len(rectParts) < 4 {
			continue
		}
		// UIA 的矩形是屏幕坐标；减去窗口位置换成窗口截图坐标（以窗口左上角为原点）。
		x := atoi(rectParts[0]) - int(rc.Left)
		y := atoi(rectParts[1]) - int(rc.Top)
		w := atoi(rectParts[2])
		h := atoi(rectParts[3])
		if w <= 0 || h <= 0 {
			continue
		}
		cx := x + w/2
		cy := y + h/2
		if cx < 0 || cy < 0 || cx >= int(rc.Right-rc.Left) || cy >= int(rc.Bottom-rc.Top) {
			continue
		}
		name := strings.TrimSpace(parts[1])
		if len(name) > 80 {
			name = name[:80] + "…"
		}
		elems = append(elems, TreeElem{
			Ref:  len(elems) + 1,
			Name: name,
			X:    cx,
			Y:    cy,
			W:    w,
			H:    h,
		})
		if len(elems) >= maxElems {
			break
		}
	}
	if len(elems) == 0 && failed != "" {
		return nil, title, fmt.Errorf("%s", failed)
	}
	return elems, title, nil
}

func atoi(s string) int {
	n := 0
	neg := false
	s = strings.TrimSpace(s)
	for i, ch := range []rune(s) {
		if i == 0 && ch == '-' {
			neg = true
			continue
		}
		if ch < '0' || ch > '9' {
			break
		}
		n = n*10 + int(ch - '0')
	}
	if neg {
		n = -n
	}
	return n
}

// --- 窗口消息投递（默认输入路径） ---

func clientOrigin(hwnd uintptr) winPoint {
	pt := winPoint{X: 0, Y: 0}
	procCTS.Call(hwnd, uintptr(unsafe.Pointer(&pt)))
	return pt
}

// toClientCoords 把窗口截图坐标（窗口矩形左上为原点）转成客户区坐标（投递窗口鼠标消息用）。
func toClientCoords(hwnd uintptr, rc rect, x, y int) (int, int) {
	screenX := int(rc.Left) + x
	screenY := int(rc.Top) + y
	org := clientOrigin(hwnd)
	cx := screenX - int(org.X)
	cy := screenY - int(org.Y)
	if cx < 0 {
		cx = 0
	}
	if cy < 0 {
		cy = 0
	}
	return cx, cy
}

func lparamOf(x, y int) uintptr {
	return uintptr(((y & 0xFFFF) << 16) | (x & 0xFFFF))
}

func postMsg(hwnd uintptr, msg uintptr, wparam uintptr, lparam uintptr) {
	procPM.Call(hwnd, msg, wparam, lparam)
}

func postClickMessages(hwnd uintptr, cx, cy int, button string) {
	lp := lparamOf(cx, cy)
	postMsg(hwnd, wmMouseMov, 0, lp)
	var down, up, wdown uintptr
	switch button {
	case "right":
		down, up, wdown = wmRButDown, wmRButUp, mkRButDown
	case "middle":
		down, up, wdown = wmMButDown, wmMButUp, mkMButDown
	default:
		down, up, wdown = wmLButDown, wmLButUp, mkLButDown
	}
	postMsg(hwnd, down, wdown, lp)
	time.Sleep(15 * time.Millisecond)
	postMsg(hwnd, up, 0, lp)
	if button == "double" {
		time.Sleep(40 * time.Millisecond)
		postMsg(hwnd, down, wdown, lp)
		time.Sleep(15 * time.Millisecond)
		postMsg(hwnd, up, 0, lp)
	}
}

func focusWindowOf(hwnd uintptr) uintptr {
	var pid uint32
	tid, _, _ := procGWTP.Call(hwnd, uintptr(unsafe.Pointer(&pid)))
	if tid == 0 {
		return 0
	}
	procATI.Call(tid, 1)
	defer procATI.Call(tid, 0)
	f, _, _ := procFOC.Call()
	return f
}

// --- 系统输入（需要窗口在前台） ---

func windowInForeground(hwnd uintptr) bool {
	fg, _, _ := procFG.Call()
	if fg == 0 {
		return false
	}
	if fg == hwnd {
		return true
	}
	// 对话框/子窗口为前台时同一进程也算
	pid1 := windowPid(fg)
	pid2 := windowPid(hwnd)
	return pid1 != 0 && pid1 == pid2
}

func requireForeground(hwnd uintptr) error {
	if !windowInForeground(hwnd) {
		return errors.New("系统键鼠输入要求目标窗口在前台：先调「电脑激活」把窗口带到前台，再重试")
	}
	return nil
}

// --- 各动作平台实现 ---

func platformClick(window string, x, y int, button string, useSys bool) error {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return err
	}
	rc, err := windowRect(hwnd)
	if err != nil {
		return err
	}
	if x < 0 || y < 0 || x >= int(rc.Right-rc.Left) || y >= int(rc.Bottom-rc.Top) {
		return fmt.Errorf("坐标 (%d,%d) 超出窗口范围（%d×%d）：坐标以窗口截图左上角为原点", x, y, rc.Right-rc.Left, rc.Bottom-rc.Top)
	}
	if useSys {
		if err := requireForeground(hwnd); err != nil {
			return err
		}
		screenX := int(rc.Left) + x
		screenY := int(rc.Top) + y
		if err := setCursor(screenX, screenY); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
		return sendClickEvents(button)
	}
	cx, cy := toClientCoords(hwnd, rc, x, y)
	postClickMessages(hwnd, cx, cy, button)
	return nil
}

func setCursor(x, y int) error {
	r, _, callErr := procSCP.Call(uintptr(x), uintptr(y))
	if r == 0 {
		if callErr != nil {
			return fmt.Errorf("移动鼠标失败：%v", callErr)
		}
		return errors.New("移动鼠标失败")
	}
	return nil
}

func sendClickEvents(button string) error {
	var down, up uint32
	switch button {
	case "right":
		down, up = mouseRightDown, mouseRightUp
	case "middle":
		down, up = mouseMiddleDown, mouseMiddleUp
	default:
		down, up = mouseLeftDown, mouseLeftUp
	}
	if button == "double" {
		if err := sendInputs([]input{mouseEvent(down, 0, 0, 0), mouseEvent(up, 0, 0, 0)}); err != nil {
			return err
		}
		time.Sleep(50 * time.Millisecond)
		return sendInputs([]input{mouseEvent(down, 0, 0, 0), mouseEvent(up, 0, 0, 0)})
	}
	return sendInputs([]input{mouseEvent(down, 0, 0, 0), mouseEvent(up, 0, 0, 0)})
}

func platformDrag(window string, x, y, toX, toY, ms int, useSys bool) error {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return err
	}
	rc, err := windowRect(hwnd)
	if err != nil {
		return err
	}
	w0 := int(rc.Right - rc.Left)
	h0 := int(rc.Bottom - rc.Top)
	if x < 0 || y < 0 || x >= w0 || y >= h0 {
		return fmt.Errorf("起点 (%d,%d) 超出窗口范围（%d×%d）", x, y, w0, h0)
	}
	if toX < 0 || toY < 0 || toX >= w0 || toY >= h0 {
		return fmt.Errorf("终点 (%d,%d) 超出窗口范围（%d×%d）", toX, toY, w0, h0)
	}
	if useSys {
		if err := requireForeground(hwnd); err != nil {
			return err
		}
		if err := setCursor(int(rc.Left)+x, int(rc.Top)+y); err != nil {
			return err
		}
		time.Sleep(30 * time.Millisecond)
		if err := sendInputs([]input{mouseEvent(mouseLeftDown, 0, 0, 0)}); err != nil {
			return err
		}
		const steps = 20
		stepDelay := time.Duration(ms) * time.Millisecond / steps
		if stepDelay < time.Millisecond {
			stepDelay = time.Millisecond
		}
		for i := 1; i <= steps; i++ {
			px := int(rc.Left) + x + (toX-x)*i/steps
			py := int(rc.Top) + y + (toY-y)*i/steps
			procSCP.Call(uintptr(px), uintptr(py))
			time.Sleep(stepDelay)
		}
		return sendInputs([]input{mouseEvent(mouseLeftUp, 0, 0, 0)})
	}
	cx1, cy1 := toClientCoords(hwnd, rc, x, y)
	cx2, cy2 := toClientCoords(hwnd, rc, toX, toY)
	postMsg(hwnd, wmMouseMov, 0, lparamOf(cx1, cy1))
	time.Sleep(20 * time.Millisecond)
	postMsg(hwnd, wmLButDown, mkLButDown, lparamOf(cx1, cy1))
	const steps = 16
	for i := 1; i <= steps; i++ {
		cx := cx1 + (cx2-cx1)*i/steps
		cy := cy1 + (cy2-cy1)*i/steps
		time.Sleep(12 * time.Millisecond)
		postMsg(hwnd, wmMouseMov, mkLButDown, lparamOf(cx, cy))
	}
	time.Sleep(15 * time.Millisecond)
	postMsg(hwnd, wmLButUp, 0, lparamOf(cx2, cy2))
	return nil
}

func platformScroll(window string, x, y int, down bool, ticks int) error {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return err
	}
	rc, err := windowRect(hwnd)
	if err != nil {
		return err
	}
	if x < 0 || y < 0 || x >= int(rc.Right-rc.Left) || y >= int(rc.Bottom-rc.Top) {
		return fmt.Errorf("坐标 (%d,%d) 超出窗口范围", x, y)
	}
	if err := requireForeground(hwnd); err != nil {
		return err
	}
	if err := setCursor(int(rc.Left)+x, int(rc.Top)+y); err != nil {
		return err
	}
	time.Sleep(30 * time.Millisecond)
	delta := int32(120 * ticks)
	if down {
		delta = -delta
	}
	return sendInputs([]input{mouseEvent(mouseWheel, 0, 0, uint32(delta))})
}

var vkNames = map[string]uint16{
	"enter": 0x0D, "回车": 0x0D, "return": 0x0D,
	"esc": 0x1B, "escape": 0x1B,
	"tab": 0x09,
	"space": 0x20, "空格": 0x20,
	"backspace": 0x08, "退格": 0x08,
	"delete": 0x2E, "del": 0x2E,
	"insert": 0x2D, "ins": 0x2D,
	"home": 0x24, "end": 0x23,
	"pageup": 0x21, "pgup": 0x21,
	"pagedown": 0x22, "pgdn": 0x22,
	"up": 0x26, "上": 0x26,
	"down": 0x28, "下": 0x28,
	"left": 0x25, "左": 0x25,
	"right": 0x27, "右": 0x27,
	"capslock": 0x14,
	"printscreen": 0x2C, "prtsc": 0x2C,
	"f1": 0x70, "f2": 0x71, "f3": 0x72, "f4": 0x73,
	"f5": 0x74, "f6": 0x75, "f7": 0x76, "f8": 0x77,
	"f9": 0x78, "f10": 0x79, "f11": 0x7A, "f12": 0x7B,
}

var vkModifiers = map[string]uint16{
	"ctrl": 0x11, "control": 0x11, "ctl": 0x11, "ctrl键": 0x11,
	"alt": 0x12,
	"shift": 0x10,
	"win": 0x5B, "windows": 0x5B, "徽标": 0x5B, "meta": 0x5B,
}

func isExtendedKey(vk uint16) bool {
	switch vk {
	case 0x21, 0x22, 0x23, 0x24, 0x25, 0x26, 0x27, 0x28, 0x2C, 0x2D, 0x2E, 0x5B, 0x5C, 0x5D, 0x90, 0xA3, 0xA5:
		return true
	}
	return false
}

func resolveMainKey(part string) (vk uint16, implicitShift bool, err error) {
	lower := strings.ToLower(part)
	if code, ok := vkNames[lower]; ok {
		return code, false, nil
	}
	runes := []rune(part)
	if len(runes) != 1 {
		return 0, false, fmt.Errorf("不认识的按键：%s（可用 Enter / Esc / Tab / Backspace / Delete / 方向键 / F1-F12 / 单个字母或符号 / Ctrl+C 这类组合）", part)
	}
	ch := runes[0]
	if ch > 0x7F {
		return 0, false, fmt.Errorf("按键 %s 不是 ASCII 字符；输入中文或任意文本请用「电脑输入」。", part)
	}
	res, _, _ := procVKS.Call(uintptr(ch))
	scan := int16(res)
	if scan == -1 {
		return 0, false, fmt.Errorf("当前键盘布局打不出按键：%s", part)
	}
	vk = uint16(scan & 0xFF)
	shiftState := byte(uint16(scan) >> 8)
	return vk, shiftState&1 != 0, nil
}

// keyChord 解析按键写法（如 Ctrl+C / Alt+F4）→ 修饰键 + 主键。
func keyChord(spec string) (mods []uint16, vk uint16, err error) {
	rawParts := strings.Split(spec, "+")
	if len(rawParts) >= 2 && strings.TrimSpace(rawParts[len(rawParts)-1]) == "" {
		rawParts = append(rawParts[:len(rawParts)-1], "+")
	}
	parts := make([]string, 0, len(rawParts))
	for _, p := range rawParts {
		p = strings.TrimSpace(p)
		if p != "" {
			parts = append(parts, p)
		}
	}
	if len(parts) == 0 {
		return nil, 0, errors.New("没有给出按键名")
	}
	for i := 0; i < len(parts)-1; i++ {
		code, ok := vkModifiers[strings.ToLower(parts[i])]
		if !ok {
			return nil, 0, fmt.Errorf("不认识的修饰键：%s（可用 Ctrl / Alt / Shift / Win）", parts[i])
		}
		mods = append(mods, code)
	}
	vk, implicitShift, e := resolveMainKey(parts[len(parts)-1])
	if e != nil {
		return nil, 0, e
	}
	if implicitShift {
		hasShift := false
		for _, m := range mods {
			if m == 0x10 {
				hasShift = true
			}
		}
		if !hasShift {
			mods = append(mods, 0x10)
		}
	}
	return mods, vk, nil
}

func postKeyMessage(hwnd uintptr, mods []uint16, vk uint16) {
	for _, m := range mods {
		postMsg(hwnd, wmKeyDown, uintptr(m), 1)
	}
	postMsg(hwnd, wmKeyDown, uintptr(vk), 1)
	time.Sleep(15 * time.Millisecond)
	postMsg(hwnd, wmKeyUp, uintptr(vk), 1)
	for i := len(mods) - 1; i >= 0; i-- {
		postMsg(hwnd, wmKeyUp, uintptr(mods[i]), 1)
	}
}

func sendKeyEvents(mods []uint16, vk uint16) error {
	events := make([]input, 0, len(mods)*2+2)
	for _, m := range mods {
		flags := uint32(0)
		if isExtendedKey(m) {
			flags |= keyExtend
		}
		events = append(events, keyEvent(m, 0, flags))
	}
	downFlags := uint32(0)
	upFlags := uint32(keyUp)
	if isExtendedKey(vk) {
		downFlags |= keyExtend
		upFlags |= keyExtend
	}
	events = append(events, keyEvent(vk, 0, downFlags), keyEvent(vk, 0, upFlags))
	for i := len(mods) - 1; i >= 0; i-- {
		flags := uint32(keyUp)
		if isExtendedKey(mods[i]) {
			flags |= keyExtend
		}
		events = append(events, keyEvent(mods[i], 0, flags))
	}
	return sendInputs(events)
}

func platformType(window, text string, useSys bool) error {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return err
	}
	if useSys {
		if err := requireForeground(hwnd); err != nil {
			return err
		}
		return sendTextEvents(text)
	}
	focus := focusWindowOf(hwnd)
	if focus == 0 {
		return errors.New("拿不到目标窗口的焦点控件：先用「电脑点击」点一下输入框；或改用系统键盘（传 use_system_input）")
	}
	units := utf16.Encode([]rune(text))
	const batch = 32
	for i := 0; i < len(units); i += batch {
		end := i + batch
		if end > len(units) {
			end = len(units)
		}
		for _, u := range units[i:end] {
			postMsg(focus, wmChar, uintptr(u), 1)
		}
		time.Sleep(4 * time.Millisecond)
	}
	return nil
}

func sendTextEvents(text string) error {
	units := utf16.Encode([]rune(text))
	const batch = 32
	for i := 0; i < len(units); i += batch {
		end := i + batch
		if end > len(units) {
			end = len(units)
		}
		events := make([]input, 0, (end-i)*2)
		for _, u := range units[i:end] {
			events = append(events, keyEvent(0, u, keyUnicode))
			events = append(events, keyEvent(0, u, keyUnicode|keyUp))
		}
		if err := sendInputs(events); err != nil {
			return err
		}
		time.Sleep(4 * time.Millisecond)
	}
	return nil
}

func platformKey(window, spec string, useSys bool) error {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return err
	}
	mods, vk, err := keyChord(spec)
	if err != nil {
		return err
	}
	if useSys {
		if err := requireForeground(hwnd); err != nil {
			return err
		}
		return sendKeyEvents(mods, vk)
	}
	focus := focusWindowOf(hwnd)
	if focus == 0 {
		focus = hwnd
	}
	postKeyMessage(focus, mods, vk)
	return nil
}

func platformActivate(window string) (string, error) {
	hwnd, err := parseWindowID(window)
	if err != nil {
		return "", err
	}
	title := windowTitle(hwnd)
	if title == "" {
		return "", errors.New("窗口不存在或没有标题（可能已关闭）：重新调「电脑窗口列表」")
	}
	if min, _, _ := procII.Call(hwnd); min != 0 {
		procSW.Call(hwnd, 9) // SW_RESTORE
		time.Sleep(120 * time.Millisecond)
	}
	procSFG.Call(hwnd)
	time.Sleep(120 * time.Millisecond)
	if !windowInForeground(hwnd) {
		return title, errors.New("系统没有把该窗口切到前台（可能被锁屏或安全策略拦截）")
	}
	return title, nil
}

func platformOpen(target string) error {
	verb, err := windows.UTF16PtrFromString("open")
	if err != nil {
		return err
	}
	file, err := windows.UTF16PtrFromString(target)
	if err != nil {
		return err
	}
	r, _, _ := procSHE.Call(0,
		uintptr(unsafe.Pointer(verb)),
		uintptr(unsafe.Pointer(file)),
		0, 0, 1, // SW_SHOWNORMAL
	)
	if r <= 32 {
		return fmt.Errorf("系统没有找到或无法启动：%s（返回码 %d）", target, r)
	}
	return nil
}
