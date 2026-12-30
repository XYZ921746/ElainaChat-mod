package main

import (
	"bufio"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"time"
)

const (
	serverWaitTimeout = 45 * time.Second
	serverLogTailMax  = 8000
)

type serverProc struct {
	mu      sync.Mutex
	cmd     *exec.Cmd
	done    chan struct{}
	exitErr error
	tail    []byte
	logFile *os.File
	guard   *childGuard
}

func newInstanceToken() string {
	buf := make([]byte, 16)
	if _, err := rand.Read(buf); err != nil {
		return fmt.Sprintf("%d", time.Now().UnixNano())
	}
	return hex.EncodeToString(buf)
}

func shellEdition() string {
	if runtime.GOOS == "windows" {
		return "windows"
	}
	return runtime.GOOS
}

// resolveServerEntry 把 shell.json 的 entry 落到实际可执行文件：
// 现有配置沿用 Windows 包的 server\elaina-server.exe 写法，Linux/macOS 包用无后缀同名文件。
func resolveServerEntry(baseDir, entry string) (string, error) {
	clean := strings.ReplaceAll(strings.TrimSpace(entry), "\\", string(os.PathSeparator))
	if clean == "" {
		clean = "server" + string(os.PathSeparator) + "elaina-server"
	}
	candidates := []string{clean}
	if runtime.GOOS != "windows" && strings.HasSuffix(clean, ".exe") {
		candidates = append(candidates, strings.TrimSuffix(clean, ".exe"))
	}
	for _, c := range candidates {
		p := c
		if !filepath.IsAbs(p) {
			p = filepath.Join(baseDir, p)
		}
		if st, err := os.Stat(p); err == nil && !st.IsDir() {
			return p, nil
		}
	}
	return "", fmt.Errorf("找不到服务端程序：%s", filepath.Join(baseDir, clean))
}

func startServer(paths shellPaths, port int, instance string) (*serverProc, error) {
	entry, err := resolveServerEntry(paths.baseDir, paths.config.Entry)
	if err != nil {
		return nil, err
	}
	logsDir := filepath.Join(paths.appDir, "logs")
	if err := os.MkdirAll(logsDir, 0o755); err != nil {
		return nil, fmt.Errorf("创建日志目录失败：%w", err)
	}
	logFile, err := os.OpenFile(filepath.Join(logsDir, "server.log"), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o644)
	if err != nil {
		return nil, fmt.Errorf("打开服务端日志失败：%w", err)
	}
	_, _ = fmt.Fprintf(logFile, "\r\n===== %s 启动 =====\r\n", time.Now().Format("2006-01-02 15:04:05"))

	cmd := exec.Command(entry)
	cmd.Dir = paths.appDir
	cmd.Env = append(os.Environ(),
		"OPEN_BROWSER=0",
		fmt.Sprintf("PORT=%d", port),
		"ELAINA_EDITION="+shellEdition(),
		"ELAINA_SHELL_INSTANCE="+instance,
	)
	stdout, err := cmd.StdoutPipe()
	if err != nil {
		_ = logFile.Close()
		return nil, err
	}
	stderr, err := cmd.StderrPipe()
	if err != nil {
		_ = logFile.Close()
		return nil, err
	}
	guard, _ := newChildGuard()
	hideChildConsole(cmd)
	if err := cmd.Start(); err != nil {
		guard.close()
		_ = logFile.Close()
		return nil, fmt.Errorf("无法启动服务端：%w", err)
	}
	if guard != nil {
		if err := guard.attach(cmd.Process.Pid); err != nil {
			guard.close()
			guard = nil
		}
	}

	p := &serverProc{cmd: cmd, done: make(chan struct{}), logFile: logFile, guard: guard}
	var wg sync.WaitGroup
	wg.Add(2)
	go p.pump(stdout, &wg)
	go p.pump(stderr, &wg)
	go func() {
		wg.Wait()
		waitErr := cmd.Wait()
		p.mu.Lock()
		p.exitErr = waitErr
		p.mu.Unlock()
		close(p.done)
	}()
	return p, nil
}

func (p *serverProc) pump(r io.Reader, wg *sync.WaitGroup) {
	defer wg.Done()
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for sc.Scan() {
		line := sc.Text()
		p.mu.Lock()
		if p.logFile != nil {
			_, _ = fmt.Fprintln(p.logFile, line)
		}
		p.tail = append(p.tail, line...)
		p.tail = append(p.tail, '\n')
		if len(p.tail) > serverLogTailMax {
			p.tail = p.tail[len(p.tail)-serverLogTailMax:]
		}
		p.mu.Unlock()
	}
}

func (p *serverProc) exited() bool {
	select {
	case <-p.done:
		return true
	default:
		return false
	}
}

func (p *serverProc) exitCode() int {
	p.mu.Lock()
	err := p.exitErr
	p.mu.Unlock()
	if err == nil {
		return 0
	}
	var ee *exec.ExitError
	if errors.As(err, &ee) {
		return ee.ExitCode()
	}
	return -1
}

func (p *serverProc) tailString() string {
	p.mu.Lock()
	defer p.mu.Unlock()
	return string(p.tail)
}

func (p *serverProc) stop() {
	if p == nil {
		return
	}
	p.mu.Lock()
	cmd := p.cmd
	p.mu.Unlock()
	if cmd != nil && cmd.Process != nil {
		select {
		case <-p.done:
		default:
			_ = cmd.Process.Kill()
			select {
			case <-p.done:
			case <-time.After(3 * time.Second):
			}
		}
	}
	if p.guard != nil {
		p.guard.close()
	}
	p.mu.Lock()
	if p.logFile != nil {
		_ = p.logFile.Close()
		p.logFile = nil
	}
	p.mu.Unlock()
}

// waitForServer 轮询固定端口，响应体里的 instance 必须等于本次启动生成的标识，
// 否则同端口的任意本地进程都会被误当成我们的服务。
func waitForServer(p *serverProc, port int, probePath, instance string, timeout time.Duration) error {
	deadline := time.Now().Add(timeout)
	for time.Now().Before(deadline) {
		if probeServer(port, probePath, instance) {
			return nil
		}
		if p.exited() && !probeServer(port, probePath, instance) {
			return fmt.Errorf("服务进程已退出（退出码 %d）", p.exitCode())
		}
		time.Sleep(300 * time.Millisecond)
	}
	return errors.New("等待服务端口就绪超时")
}

// probeServer 返回 /api/server-info 的原始响应体（仅在 HTTP 状态为 2xx/3xx 时返回）。
func fetchProbe(port int, probePath string) (string, bool) {
	conn, err := net.DialTimeout("tcp", fmt.Sprintf("127.0.0.1:%d", port), 250*time.Millisecond)
	if err != nil {
		return "", false
	}
	defer conn.Close()
	_ = conn.SetDeadline(time.Now().Add(time.Second))
	if _, err := fmt.Fprintf(conn, "GET %s HTTP/1.0\r\nHost: 127.0.0.1\r\nConnection: close\r\n\r\n", probePath); err != nil {
		return "", false
	}
	raw, err := io.ReadAll(io.LimitReader(conn, 64*1024))
	if err != nil && len(raw) == 0 {
		return "", false
	}
	s := string(raw)
	if !strings.HasPrefix(s, "HTTP/1.") {
		return "", false
	}
	sp := strings.IndexByte(s, ' ')
	if sp < 0 || sp+3 > len(s) {
		return "", false
	}
	code := s[sp+1 : sp+3]
	if code[0] != '2' && code[0] != '3' {
		return "", false
	}
	return s, true
}

// probeExistingApp 判断端口上是否已有 ElainaChat 服务在跑（不认 instance：可能是另一套桌面壳）。
func probeExistingApp(port int, probePath string) bool {
	body, ok := fetchProbe(port, probePath)
	if !ok {
		return false
	}
	return (strings.Contains(body, `"ok":true`) || strings.Contains(body, `"ok": true`)) &&
		strings.Contains(body, `"version"`)
}

func probeServer(port int, probePath, instance string) bool {
	if instance == "" {
		return false
	}
	s, ok := fetchProbe(port, probePath)
	if !ok {
		return false
	}
	return strings.Contains(s, `"instance":"`+instance+`"`) ||
		strings.Contains(s, `"instance": "`+instance+`"`)
}
