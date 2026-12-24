// Package pccmd 是 AI 执行本机命令的判定与执行层。
//
// 安全边界：危险命令必须先取得用户授权（由调用方强制），外部进程必须有超时与输出截断；
// 命令始终作为单个 argv 交给 shell，绝不拼进外层命令行 —— 拼接会让 `; rm -rf /`
// 逃出「这是一段脚本文本」的边界。
package pccmd

import (
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"regexp"
	"runtime"
	"strings"
	"time"
)

const (
	Timeout   = 30 * time.Second
	MaxOutput = 20000
)

type Verdict struct {
	Risk    string   `json:"risk"`
	Reasons []string `json:"reasons"`
}

type Result struct {
	OK        bool   `json:"ok"`
	Code      *int   `json:"code"`
	Stdout    string `json:"stdout"`
	Stderr    string `json:"stderr"`
	TimedOut  bool   `json:"timedOut"`
	Canceled  bool   `json:"canceled"`
	Blocked   bool   `json:"blocked"`
	Truncated bool   `json:"truncated"`
	Shell     string `json:"shell"`
}

type rule struct {
	re  *regexp.Regexp
	why string
}

var dangerousRules = []rule{
	{mustRe(`(?i)\b(rm|rmdir|del|erase|rd)\b`), "删除文件或目录"},
	{mustRe(`(?i)\bRemove-Item\b`), "删除文件或目录（PowerShell）"},
	{mustRe(`(?i)\b(Format-Volume|format)\b`), "格式化磁盘"},
	{mustRe(`(?i)\b(Clear-Content|Set-Content)\b`), "清空或覆盖文件内容"},
	{mustRe(`(?i)\b(truncate|shred|wipe)\b`), "销毁数据"},
	{mustRe(`(?i)\b(shutdown|Restart-Computer|Stop-Computer)\b`), "关机或重启电脑"},
	{mustRe(`(?i)\b(logoff|tsdiscon)\b`), "注销当前用户"},
	{mustRe(`(?i)\bStop-Process\b|\btaskkill\b|\bkill(all)?\b`), "强制结束进程"},
	{mustRe(`(?i)\b(runas|sudo|gsudo)\b`), "提权执行"},
	{mustRe(`(?i)\bnet\s+(user|localgroup)\b`), "增删用户或改用户组"},
	{mustRe(`(?i)\b(takeown|icacls|cacls|Set-Acl)\b`), "修改文件权限或所有权"},
	{mustRe(`(?i)\b(New-LocalUser|Add-LocalGroupMember|Set-LocalUser)\b`), "创建或修改本地账户"},
	{mustRe(`(?i)\breg\s+(add|delete|import|restore|copy|save)\b`), "修改注册表"},
	{mustRe(`(?i)\b(New-ItemProperty|Set-ItemProperty|Remove-ItemProperty)\b`), "修改注册表"},
	{mustRe(`(?i)\b(bcdedit|bootrec|diskpart)\b`), "修改启动配置或磁盘分区"},
	{mustRe(`(?i)\b(Set-ExecutionPolicy|sc\.exe|New-Service|Stop-Service|Start-Service)\b`), "修改执行策略或系统服务"},
	{mustRe(`(?i)\b(Invoke-WebRequest|Invoke-RestMethod|curl|wget|certutil|bitsadmin)\b`), "下载文件（可能被用于下载并执行）"},
	{mustRe(`(?i)\b(iex|Invoke-Expression|Start-Process)\b`), "动态执行代码或启动进程"},
	{mustRe(`(?i)\b(EncodedCommand|-enc\b|-e\s+[A-Za-z0-9+/=]{40,})`), "执行 Base64 编码的命令（常用于隐藏意图）"},
	{mustRe(`(?i)\|\s*(bash|sh|zsh|powershell|pwsh|cmd|iex|Invoke-Expression)\b`), "把内容通过管道直接交给解释器执行"},
	// 目录联接 / 符号链接把别的目录包装成普通路径：AI 先建联接、再操作「联接里的文件」，
	// 路径形状就与目标目录不相干了（agent 包的写保护按真实路径判，这里是同一道边界的前置闸）。
	{mustRe(`(?i)\bmklink\b`), "创建目录联接 / 符号链接（可把受保护目录包装成普通路径）"},
	{mustRe(`(?i)-ItemType\s+(Junction|SymbolicLink|HardLink)\b`), "创建目录联接 / 符号链接（PowerShell）"},
	{mustRe(`(?i)\b(mkfs|fdisk|dd)\b`), "磁盘底层操作"},
	{mustRe(`(?i)\bchkdsk\b.*\/f`), "修复磁盘（会改动文件系统）"},
	{mustRe(`(?i)\b(netsh|ipconfig)\b.*\b(set|release|renew|reset)\b`), "修改网络配置"},
	{mustRe(`(?i)\broute\s+(add|delete)\b`), "修改路由表"},
}

// 重定向到系统关键路径不靠命令名判定：`echo x > C:\Windows\...` 用的全是无害命令。
var dangerousTarget = mustRe(`(?i)(?:>>?|Out-File|Set-Content|Add-Content)\s*['"]?([A-Za-z]:\\|\\\\|/(?:etc|bin|usr|boot|dev)/)`)

func mustRe(pattern string) *regexp.Regexp { return regexp.MustCompile(pattern) }

// Classify 返回风险级别与命中原因。safe 不等于「可以免确认」：
// strict 档每条都要确认，判风险只为 auto 档服务。
func Classify(command string) Verdict {
	text := strings.TrimSpace(command)
	if text == "" {
		return Verdict{Risk: "safe"}
	}
	reasons := []string{}
	seen := map[string]bool{}
	for _, r := range dangerousRules {
		if r.re.MatchString(text) && !seen[r.why] {
			seen[r.why] = true
			reasons = append(reasons, r.why)
		}
	}
	if dangerousTarget.MatchString(text) && !seen["把输出重定向到系统关键路径"] {
		reasons = append(reasons, "把输出重定向到系统关键路径")
	}
	risk := "safe"
	if len(reasons) > 0 {
		risk = "dangerous"
	}
	return Verdict{Risk: risk, Reasons: reasons}
}

func AvailableShells() []string {
	if runtime.GOOS == "windows" {
		return []string{"powershell", "cmd"}
	}
	return []string{"sh"}
}

// commitMessageRe 认 git commit 的内联消息参数（含 -am / -m"..."）；缺了它会拉起编辑器等输入。
var commitMessageRe = mustRe(`(?i)(^|\s)(?:-[a-z]*m|--message(?:=|\s)|-F\b|--file(?:=|\s)|-C\b|--reuse-message(?:=|\s)|--no-edit\b)`)

// DetectInteractive 找出会等待 stdin / 按键的命令。它们在没有终端的执行环境里只会挂到超时，
// 还会留下占着管道的子进程，所以要在启动前拒绝，而不是交给超时兜底。
func DetectInteractive(command string) string {
	for _, segment := range splitCommandSegments(command) {
		tokens := commandTokens(segment)
		if len(tokens) == 0 {
			continue
		}
		tokens = stripCommandPrefix(tokens)
		if len(tokens) == 0 {
			continue
		}
		head := programName(tokens[0])
		args := tokens[1:]
		if reason := interactiveHead(head, args); reason != "" {
			return reason
		}
		if head == "git" && len(args) > 0 && strings.EqualFold(args[0], "commit") &&
			!commitMessageRe.MatchString(" "+strings.Join(args, " ")+" ") {
			return "git commit 缺少 -m/--message，会打开编辑器等待输入"
		}
		if head == "set" && len(args) > 0 && strings.HasPrefix(strings.ToLower(args[0]), "/p") {
			return "set /p 会等待用户输入"
		}
	}
	return ""
}

func splitCommandSegments(text string) []string {
	var out []string
	var buf strings.Builder
	var quote rune
	flush := func() {
		out = append(out, buf.String())
		buf.Reset()
	}
	for _, r := range text {
		switch {
		case quote != 0:
			buf.WriteRune(r)
			if r == quote {
				quote = 0
			}
		case r == '\'' || r == '"':
			quote = r
			buf.WriteRune(r)
		case r == '|' || r == ';' || r == '&' || r == '\n':
			flush()
		default:
			buf.WriteRune(r)
		}
	}
	flush()
	return out
}

func commandTokens(segment string) []string {
	var out []string
	var buf strings.Builder
	var quote rune
	flush := func() {
		if buf.Len() > 0 {
			out = append(out, buf.String())
			buf.Reset()
		}
	}
	for _, r := range segment {
		switch {
		case quote != 0:
			if r == quote {
				quote = 0
			} else {
				buf.WriteRune(r)
			}
		case r == '\'' || r == '"':
			quote = r
		case r == ' ' || r == '\t' || r == '\r':
			flush()
		default:
			buf.WriteRune(r)
		}
	}
	flush()
	return out
}

// programName 取可执行名：去掉路径与 Windows 的 .exe/.com，避免 D:\tools\vim.exe 逃过判定。
func programName(token string) string {
	name := strings.ToLower(strings.TrimSpace(token))
	if i := strings.LastIndexAny(name, "/\\"); i >= 0 {
		name = name[i+1:]
	}
	name = strings.TrimSuffix(name, ".exe")
	name = strings.TrimSuffix(name, ".com")
	return name
}

var commandWrappers = map[string]bool{
	"sudo": true, "doas": true, "env": true, "command": true,
	"exec": true, "nohup": true, "nice": true, "time": true,
}

var wrapperValueOptions = map[string]map[string]bool{
	"sudo": {"-u": true, "-g": true, "-p": true, "-c": true, "-C": true, "-h": true, "-r": true, "-t": true, "-U": true},
	"nice": {"-n": true},
	"env":  {"-u": true, "--unset": true},
	"time": {"-f": true, "-o": true, "--format": true, "--output": true},
}

func stripCommandPrefix(tokens []string) []string {
	i := 0
	for i < len(tokens) {
		if strings.Contains(tokens[i], "=") && !strings.HasPrefix(tokens[i], "-") &&
			!strings.ContainsAny(tokens[i], "/\\") {
			i++
			continue
		}
		wrapper := programName(tokens[i])
		if !commandWrappers[wrapper] {
			break
		}
		i++
		valueOptions := wrapperValueOptions[wrapper]
		for i < len(tokens) && strings.HasPrefix(tokens[i], "-") {
			option := strings.ToLower(tokens[i])
			i++
			if valueOptions[option] && i < len(tokens) {
				i++
			}
		}
	}
	return tokens[i:]
}

func interactiveHead(head string, args []string) string {
	if len(args) > 0 {
		allInfo := true
		for _, arg := range args {
			if !isInfoFlag(arg) {
				allInfo = false
				break
			}
		}
		if allInfo {
			return ""
		}
	}
	switch head {
	case "vim", "vi", "nvim", "nano", "pico", "emacs", "ed", "joe", "micro", "kak":
		return head + " 是交互式编辑器"
	case "less", "more", "most", "pg":
		return head + " 是交互式分页器"
	case "top", "htop", "btop", "atop", "watch":
		return head + " 会持续占用终端并等待交互"
	case "man":
		return "man 会打开分页器等待按键"
	case "pause":
		return "pause 会等待按键"
	case "choice":
		return "choice 会等待按键选择"
	case "read", "read-host":
		return head + " 会等待标准输入"
	case "out-gridview":
		return "Out-GridView 会打开交互窗口"
	case "ssh":
		if sshHasRemoteCommand(args) {
			return ""
		}
		return "ssh 登录会话会等待密码或交互"
	case "telnet", "ftp", "sftp":
		return head + " 会话会等待交互"
	case "mysql", "mariadb", "psql", "sqlite3", "redis-cli", "mongo", "mongosh":
		if databaseNonInteractive(head, args) {
			return ""
		}
		return head + " 默认进入交互终端"
	case "python", "python3", "py", "node", "nodejs", "deno", "bun", "irb",
		"php", "ruby", "perl", "lua", "julia", "rscript", "r":
		if interpreterNonInteractive(args) {
			return ""
		}
		return head + " 默认进入交互解释器"
	case "cmd":
		if hasAnyFold(args, "/c") {
			return ""
		}
		return "cmd 默认进入交互 shell"
	case "powershell", "pwsh":
		if hasAnyFold(args, "-command", "-c", "-file", "-f", "-encodedcommand", "-e", "-ec") {
			return ""
		}
		return head + " 默认进入交互 shell"
	}
	return ""
}

// sshHasRemoteCommand：host 之后还有非选项参数，说明是「登录后执行一条命令」。
// 只有 host 的 ssh 会停在登录会话里等密码 / 指纹确认。
func sshHasRemoteCommand(args []string) bool {
	valueOptions := map[string]bool{
		"-b": true, "-c": true, "-d": true, "-e": true, "-f": true, "-i": true,
		"-j": true, "-l": true, "-m": true, "-o": true, "-p": true, "-s": true,
		"-w": true, "-B": true, "-F": true, "-I": true, "-L": true, "-O": true,
		"-Q": true, "-R": true, "-S": true, "-W": true,
	}
	hostSeen := false
	for i := 0; i < len(args); i++ {
		arg := args[i]
		if strings.HasPrefix(arg, "-") {
			if valueOptions[strings.ToLower(arg)] && i+1 < len(args) {
				i++
			}
			continue
		}
		if !hostSeen {
			hostSeen = true
			continue
		}
		return true
	}
	return false
}

func databaseNonInteractive(head string, args []string) bool {
	switch head {
	case "mysql", "mariadb":
		return hasAnyFold(args, "-e", "--execute", "--batch", "-B")
	case "psql":
		return hasAnyFold(args, "-c", "--command", "-f", "--file")
	case "sqlite3":
		return len(args) >= 2
	case "redis-cli":
		for _, arg := range args {
			if !strings.HasPrefix(arg, "-") {
				return true
			}
		}
		return false
	case "mongo", "mongosh":
		return hasAnyFold(args, "--eval", "-e")
	}
	return false
}

func interpreterNonInteractive(args []string) bool {
	if len(args) == 0 {
		return false
	}
	for _, arg := range args {
		lower := strings.ToLower(arg)
		if lower == "-i" || lower == "--interactive" {
			return false
		}
	}
	for _, arg := range args {
		lower := strings.ToLower(arg)
		switch lower {
		case "-c", "--command", "-e", "--eval", "-m", "--module", "-p", "--print", "-r", "--run":
			return true
		}
		if isInfoFlag(arg) {
			continue
		}
		if !strings.HasPrefix(arg, "-") {
			return true
		}
	}
	for _, arg := range args {
		if !isInfoFlag(arg) {
			return false
		}
	}
	return true
}

func isInfoFlag(arg string) bool {
	switch strings.ToLower(arg) {
	case "-v", "--version", "-h", "--help", "-?":
		return true
	}
	return false
}

func hasAnyFold(args []string, values ...string) bool {
	for _, arg := range args {
		lower := strings.ToLower(arg)
		for _, value := range values {
			if lower == strings.ToLower(value) {
				return true
			}
		}
	}
	return false
}

func BuildArgv(shell, command string) (string, []string) {
	switch shell {
	case "cmd":
		return "cmd.exe", []string{"/d", "/s", "/c", "chcp 65001>nul & " + command}
	case "sh":
		return "sh", []string{"-c", command}
	default:
		// -NoProfile 避免加载用户 profile（里面可能有任意代码），-NonInteractive 避免等输入；
		// 编码设置包 try/catch，个别无控制台句柄的环境会抛异常，命令本身必须照常执行。
		return "powershell.exe", []string{
			"-NoProfile", "-NonInteractive", "-Command",
			`try { [Console]::OutputEncoding=[System.Text.Encoding]::UTF8 } catch {}; ` + command,
		}
	}
}

func Run(command, shell, cwd string, timeout time.Duration) Result {
	return RunContext(context.Background(), command, shell, cwd, timeout)
}

// RunContext 让调用方用请求上下文取消执行：取消会杀掉整棵进程树，而不是只杀 shell 本身。
// 只杀父进程时，Windows 的 cmd / PowerShell 派生的子进程仍握着输出管道，界面会等到超时才停。
func RunContext(parent context.Context, command, shell, cwd string, timeout time.Duration) Result {
	if parent == nil {
		parent = context.Background()
	}
	shells := AvailableShells()
	selected := shells[0]
	for _, candidate := range shells {
		if candidate == shell {
			selected = candidate
			break
		}
	}
	if reason := DetectInteractive(command); reason != "" {
		return Result{Shell: selected, Blocked: true, Stderr: "这条命令会等待交互输入，无法在后台执行：" + reason}
	}
	if timeout <= 0 {
		timeout = Timeout
	}
	file, args := BuildArgv(selected, command)

	ctx, cancel := context.WithTimeout(parent, timeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, file, args...)
	cmd.Dir = cwd
	cmd.Env = append(os.Environ(), "PAGER=cat", "GIT_PAGER=cat", "LESS=FRX")
	tree := newProcessTree()
	defer tree.close()
	tree.prepare(cmd)
	cmd.Cancel = func() error {
		tree.kill(cmd)
		return nil
	}
	// 命令派生的后台孙进程会握住输出管道，进程退出后 Run 仍会等 io 拷贝结束；
	// WaitDelay 给这段等待一个上限，避免命令本身结束了却永不返回。
	cmd.WaitDelay = 5 * time.Second

	stdout := &limitedWriter{limit: MaxOutput}
	stderr := &limitedWriter{limit: MaxOutput}
	cmd.Stdout = stdout
	cmd.Stderr = stderr

	if err := cmd.Start(); err != nil {
		return Result{
			Shell:  selected,
			Stderr: strings.TrimSpace(err.Error()),
		}
	}
	tree.attach(cmd.Process.Pid)
	err := cmd.Wait()
	result := Result{
		Shell:     selected,
		Stdout:    stdout.String(),
		Stderr:    stderr.String(),
		Truncated: stdout.truncated || stderr.truncated,
	}
	if parent.Err() == context.Canceled {
		result.Canceled = true
		result.Stderr = strings.TrimSpace(result.Stderr)
		if result.Stderr == "" {
			result.Stderr = "命令已取消。"
		}
		return result
	}
	if ctx.Err() == context.DeadlineExceeded {
		result.TimedOut = true
		result.Stderr = strings.TrimSpace(result.Stderr)
		if result.Stderr == "" {
			result.Stderr = "命令超时，已被强制结束。"
		}
		return result
	}
	if err == nil {
		code := 0
		result.Code = &code
		result.OK = true
		return result
	}
	var exitErr *exec.ExitError
	if errors.As(err, &exitErr) {
		code := exitErr.ExitCode()
		result.Code = &code
		return result
	}
	result.Stderr = strings.TrimSpace(result.Stderr + "\n" + err.Error())
	return result
}

func FormatResult(result Result) string {
	if result.Blocked {
		return "⚠️ " + strings.TrimSpace(result.Stderr)
	}
	lines := []string{"shell：" + result.Shell}
	if result.Canceled {
		lines = append(lines, "⚠️ 命令已取消。")
	} else if result.TimedOut {
		lines = append(lines, "⚠️ 命令超时，已被强制结束。")
	} else if result.Code == nil {
		lines = append(lines, "退出码：（无，进程被信号结束）")
	} else {
		lines = append(lines, fmt.Sprintf("退出码：%d", *result.Code))
	}
	if result.Stdout != "" {
		lines = append(lines, "", "--- 标准输出 ---", strings.TrimRight(result.Stdout, "\r\n"))
	}
	if result.Stderr != "" {
		lines = append(lines, "", "--- 标准错误 ---", strings.TrimRight(result.Stderr, "\r\n"))
	}
	if result.Stdout == "" && result.Stderr == "" {
		lines = append(lines, "", "（没有任何输出）")
	}
	return strings.Join(lines, "\n")
}

type limitedWriter struct {
	buf       strings.Builder
	limit     int
	truncated bool
}

func (w *limitedWriter) Write(p []byte) (int, error) {
	remaining := w.limit - w.buf.Len()
	if remaining <= 0 {
		w.truncated = true
		return len(p), nil
	}
	if len(p) > remaining {
		w.buf.Write(p[:remaining])
		w.truncated = true
		return len(p), nil
	}
	w.buf.Write(p)
	return len(p), nil
}

func (w *limitedWriter) String() string {
	text := w.buf.String()
	if w.truncated {
		text += fmt.Sprintf("\n…（输出超过 %d 字符，已截断）", w.limit)
	}
	return text
}
