package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"time"

	"hifihub/server/internal/config"
)

// The "admin" subcommand exists because a headless Linux install has no browser on
// the machine it is managing, and the administrator context deliberately only
// accepts HTTPS or a local connection. Talking to the control socket is the one
// path that needs neither: the filesystem permission on the socket is the
// credential, so root (or the user the service runs as) can initialize the account,
// rotate it after a lockout, approve pairing codes and read the certificate
// fingerprint that has to be compared against the browser warning.

const adminTimeout = 15 * time.Second

// adminClient issues the same HTTP requests a browser would, over the unix socket.
// The URL host stays "localhost" because the administrator gate checks the Host
// authority as well as the peer address.
type adminClient struct {
	socket string
	token  string
}

func (c *adminClient) do(ctx context.Context, method, path, body string) (int, []byte, error) {
	var in io.Reader
	if body != "" {
		in = strings.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://localhost"+path, in)
	if err != nil {
		return 0, nil, err
	}
	if body != "" {
		req.Header.Set("Content-Type", "application/json")
		// Mutations must look same-origin; the console sends the real origin and a
		// CLI has to match it exactly or the guard rejects the request.
		req.Header.Set("Origin", "http://localhost")
	}
	if c.token != "" {
		req.AddCookie(&http.Cookie{Name: "zephyr_settings_session", Value: c.token})
	}
	client := &http.Client{
		Transport: &http.Transport{DisableKeepAlives: true, DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
			return (&net.Dialer{}).DialContext(ctx, "unix", c.socket)
		}},
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer resp.Body.Close()
	data, err := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if err != nil {
		return resp.StatusCode, nil, err
	}
	for _, ck := range resp.Cookies() {
		if ck.Name == "zephyr_settings_session" && ck.Value != "" {
			c.token = ck.Value
		}
	}
	return resp.StatusCode, data, nil
}

// session asks for the loopback session the server hands out automatically once an
// administrator exists, and reports whether one is available yet.
func (c *adminClient) session(ctx context.Context) (map[string]any, error) {
	status, body, err := c.do(ctx, http.MethodGet, "/api/v1/settings/session", "")
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if err := json.Unmarshal(body, &out); err != nil {
		return nil, fmt.Errorf("unexpected reply (%d): %s", status, truncate(body))
	}
	return out, nil
}

// adminHTTPError keeps the status code alongside the server's own text. Commands
// print the message, but the status is what lets a report tell "you are not
// signed in yet" apart from "there is no HTTPS listener here".
type adminHTTPError struct {
	status int
	msg    string
}

func (e *adminHTTPError) Error() string { return fmt.Sprintf("%s (%d)", e.msg, e.status) }

// call performs a JSON request and turns a non-2xx reply into the server's own
// error text, so the operator sees "配对码须为 6 位数字" rather than a status code.
func (c *adminClient) call(ctx context.Context, method, path, body string) (map[string]any, error) {
	status, data, err := c.do(ctx, method, path, body)
	if err != nil {
		return nil, err
	}
	var out map[string]any
	if len(bytes.TrimSpace(data)) > 0 {
		if err := json.Unmarshal(data, &out); err != nil {
			return nil, fmt.Errorf("unexpected reply (%d): %s", status, truncate(data))
		}
	}
	if status >= 400 {
		msg := stringField(out, "message")
		if msg == "" {
			msg = truncate(data)
		}
		return nil, &adminHTTPError{status: status, msg: msg}
	}
	return out, nil
}

func stringField(m map[string]any, key string) string {
	if m == nil {
		return ""
	}
	if s, ok := m[key].(string); ok {
		return s
	}
	return ""
}

func truncate(b []byte) string {
	s := strings.TrimSpace(string(b))
	if len(s) > 200 {
		return s[:200] + "…"
	}
	return s
}

// jsonBody marshals only the fields a command needs; a hand-written string would
// have to escape the display name the operator types.
func jsonBody(fields map[string]any) (string, error) {
	data, err := json.Marshal(fields)
	if err != nil {
		return "", err
	}
	return string(data), nil
}

const adminUsage = `用法: hifihub-server admin <子命令> [参数]

子命令:
  status                      查看服务可达性、管理员状态、HTTPS 入口与待配对请求
  init [--name 称呼]          创建唯一管理员（密码从终端或 --password-file 读取）
  passwd [--password-file f]  重置管理员密码，其余会话立即失效
  pair ls                     列出待配对请求与已授权终端
  pair approve <配对码>        批准一个待配对请求
  pair deny <编号>             拒绝一个待配对请求
  pair revoke <编号>           撤销一个已授权终端
  cert show                   打印服务端证书指纹、有效期与可用地址
  cert pem                    输出证书 PEM（用于让手机/平板安装）

通用参数（可写在子命令前后）:
  --socket 路径               覆盖控制套接字位置（默认取服务端配置的 DataDir/admin.sock）
  --password-file 路径         从文件读取新密码；"-" 表示从标准输入整段读取

本命令只与本机控制套接字通信，不会经由网络端口。`

func adminMain(argv []string) int {
	flags, args := splitAdminArgs(argv)
	if len(args) == 0 {
		fmt.Fprintln(os.Stderr, adminUsage)
		return 2
	}
	verb, rest := args[0], args[1:]
	fs := flag.NewFlagSet("admin "+verb, flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	socket := fs.String("socket", "", "控制套接字路径")
	pwFile := fs.String("password-file", "", "新密码文件，- 表示标准输入")
	name := fs.String("name", "", "管理员称呼")
	if err := fs.Parse(flags); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			fmt.Fprintln(os.Stdout, adminUsage)
			return 0
		}
		return 2
	}
	path, err := controlSocketPath(*socket)
	if err != nil {
		fmt.Fprintln(os.Stderr, "错误:", err)
		return 1
	}
	ctx, cancel := context.WithTimeout(context.Background(), adminTimeout)
	defer cancel()
	c := &adminClient{socket: path}
	if err := runAdmin(ctx, c, path, verb, rest, *name, *pwFile); err != nil {
		fmt.Fprintln(os.Stderr, "错误:", describeAdminError(err, path))
		return 1
	}
	return 0
}

// splitAdminArgs collects the options wherever they appear and the positional words
// separately. flag.Parse stops at the first positional, so without this
// "pair approve 123456 --socket /path" would hand "--socket /path" to the verb and
// report the wrong argument count. Every option here takes a value and no positional
// (a pairing code, a grant id) can start with a dash, which is what makes the split safe.
func splitAdminArgs(argv []string) (flags, args []string) {
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if !strings.HasPrefix(tok, "-") {
			args = append(args, tok)
			continue
		}
		flags = append(flags, tok)
		if strings.ContainsRune(tok, '=') {
			continue
		}
		if i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
			i++
			flags = append(flags, argv[i])
		}
	}
	return flags, args
}

// controlSocketPath defaults to wherever the running service put its socket. The
// configuration is re-read here rather than passed over the wire because the socket
// location is the one thing the CLI must know before it can ask anything.
func controlSocketPath(override string) (string, error) {
	if s := strings.TrimSpace(override); s != "" {
		return s, nil
	}
	cfg := config.Load()
	if s := strings.TrimSpace(cfg.ControlSocket); s != "" {
		return s, nil
	}
	return "", errors.New("未配置控制套接字路径，请用 --socket 指定")
}

func runAdmin(ctx context.Context, c *adminClient, socket, verb string, args []string, name, pwFile string) error {
	switch verb {
	case "status":
		return adminStatus(ctx, c, socket)
	case "init":
		return adminInit(ctx, c, name, pwFile)
	case "passwd":
		return adminPasswd(ctx, c, pwFile)
	case "pair":
		return adminPair(ctx, c, args)
	case "cert":
		return adminCert(ctx, c, args)
	case "help", "-h", "--help":
		fmt.Println(adminUsage)
		return nil
	default:
		fmt.Fprintln(os.Stderr, adminUsage)
		return fmt.Errorf("未知子命令 %q", verb)
	}
}

func adminStatus(ctx context.Context, c *adminClient, socket string) error {
	fmt.Println("控制套接字:", socket)
	sess, err := c.session(ctx)
	if err != nil {
		return err
	}
	configured, _ := sess["configured"].(bool)
	authenticated, _ := sess["authenticated"].(bool)
	fmt.Printf("管理员账户: %s\n", yesNo(configured, "已初始化", "尚未初始化，请运行 admin init"))
	fmt.Printf("本机会话: %s\n", yesNo(authenticated, "已获得", "未获得"))
	if tls, err := c.call(ctx, http.MethodGet, "/api/v1/settings/tls", ""); err == nil {
		fmt.Println("HTTPS 监听:", httpsDisplay(stringField(tls, "https_addr")))
		fmt.Println("证书来源:", stringField(tls, "source"), "指纹:", stringField(tls, "fingerprint"))
		if until := stringField(tls, "not_after"); until != "" {
			fmt.Println("有效期至:", until)
		}
		if soon, _ := tls["expiring_soon"].(bool); soon {
			fmt.Println("提醒: 证书即将到期，浏览器可能拒绝连接")
		}
	} else {
		// On a fresh host the very first status run is unauthenticated, and "未启用"
		// there would send the operator off to fix a listener that is working fine.
		var httpErr *adminHTTPError
		if errors.As(err, &httpErr) && httpErr.status == http.StatusUnauthorized {
			fmt.Println("HTTPS 监听: admin init 之后可用 admin cert show 查看")
		} else {
			fmt.Println("HTTPS 监听: 未启用（", err, "）")
		}
	}
	if grants, err := c.call(ctx, http.MethodGet, "/api/v1/play/grants", ""); err == nil {
		fmt.Printf("待配对请求: %d 个；已授权终端: %d 台\n", countField(grants, "pending"), countField(grants, "grants"))
	}
	return nil
}

func yesNo(v bool, yes, no string) string {
	if v {
		return yes
	}
	return no
}

// httpsDisplay turns a bind address into something an operator can actually type.
// A wildcard bind is not a URL - "https://0.0.0.0:8443" is a dead end in most
// browsers - so the port is what matters and the host has to come from the machine.
func httpsDisplay(addr string) string {
	host, port, err := net.SplitHostPort(addr)
	if err != nil || port == "" {
		return addr
	}
	switch host {
	case "0.0.0.0", "::", "", "*":
		return "所有网卡的 " + port + " 端口（浏览器用 https://<本机IP>:" + port + "）"
	}
	return addr
}

func countField(m map[string]any, key string) int {
	if f, ok := m[key].(float64); ok {
		return int(f)
	}
	if list, ok := m[key].([]any); ok {
		return len(list)
	}
	return 0
}

// adminInit creates the account. The password never travels as a process argument,
// because /proc/<pid>/cmdline is world-readable on a shared host and shell history
// would keep it longer.
func adminInit(ctx context.Context, c *adminClient, name, pwFile string) error {
	sess, err := c.session(ctx)
	if err != nil {
		return err
	}
	if configured, _ := sess["configured"].(bool); configured {
		return errors.New("管理员已初始化；如需换密码请运行 admin passwd")
	}
	if canSetup, _ := sess["can_setup"].(bool); !canSetup {
		return errors.New("当前连接无法初始化管理员，请在服务端主机上以运行服务的用户执行")
	}
	password, err := readNewPassword(pwFile, "请设置管理员密码（至少 12 个字符）")
	if err != nil {
		return err
	}
	if strings.TrimSpace(name) == "" {
		name, err = promptLine("请输入管理员称呼")
		if err != nil {
			return err
		}
	}
	body, err := jsonBody(map[string]any{"password": password, "display_name": strings.TrimSpace(name)})
	if err != nil {
		return err
	}
	if _, err := c.call(ctx, http.MethodPost, "/api/v1/settings/setup", body); err != nil {
		return err
	}
	fmt.Println("管理员已创建。请在另一台设备的浏览器中打开下面给出的 HTTPS 地址，并核对证书指纹。")
	// A missing fingerprint is not a failed init: the credential is already committed,
	// and exiting non-zero here would tell the operator to run init again.
	if err := adminShowCert(ctx, c); err != nil {
		fmt.Println("提示: 暂时读不到 HTTPS 证书信息（", err, "），稍后可用 admin cert show 再查。")
	}
	return nil
}

func adminPasswd(ctx context.Context, c *adminClient, pwFile string) error {
	if _, err := c.session(ctx); err != nil {
		return err
	}
	password, err := readNewPassword(pwFile, "请设置新的管理员密码（至少 12 个字符）")
	if err != nil {
		return err
	}
	body, err := jsonBody(map[string]any{"password": password})
	if err != nil {
		return err
	}
	out, err := c.call(ctx, http.MethodPost, "/api/v1/settings/password", body)
	if err != nil {
		return err
	}
	fmt.Println("密码已更新。")
	if n := countField(out, "sessions_revoked"); n > 0 {
		fmt.Printf("其他 %d 个管理会话已退出，需要重新登录。\n", n)
	}
	return nil
}

func adminPair(ctx context.Context, c *adminClient, args []string) error {
	if _, err := c.session(ctx); err != nil {
		return err
	}
	if len(args) == 0 {
		return errors.New("pair 需要子命令：ls / approve / deny / revoke")
	}
	switch args[0] {
	case "ls":
		return adminPairList(ctx, c)
	case "approve":
		if len(args) != 2 {
			return errors.New("用法: admin pair approve <6位配对码>")
		}
		body, err := jsonBody(map[string]any{"code": args[1]})
		if err != nil {
			return err
		}
		out, err := c.call(ctx, http.MethodPost, "/api/v1/play/grants/approve", body)
		if err != nil {
			return err
		}
		fmt.Printf("已批准，授权编号 %s\n", stringField(out, "id"))
		return nil
	case "deny":
		if len(args) != 2 {
			return errors.New("用法: admin pair deny <待配对编号>")
		}
		body, err := jsonBody(map[string]any{"id": args[1]})
		if err != nil {
			return err
		}
		if _, err := c.call(ctx, http.MethodPost, "/api/v1/play/grants/deny", body); err != nil {
			return err
		}
		fmt.Println("已拒绝该配对请求。")
		return nil
	case "revoke":
		if len(args) != 2 {
			return errors.New("用法: admin pair revoke <授权编号>")
		}
		if _, err := c.call(ctx, http.MethodDelete, "/api/v1/play/grants/"+args[1], ""); err != nil {
			return err
		}
		fmt.Println("已撤销该终端的播放授权。")
		return nil
	default:
		return fmt.Errorf("未知 pair 子命令 %q", args[0])
	}
}

func adminPairList(ctx context.Context, c *adminClient) error {
	out, err := c.call(ctx, http.MethodGet, "/api/v1/play/grants", "")
	if err != nil {
		return err
	}
	fmt.Println("待配对请求:")
	printGrantRows(out["pending"])
	fmt.Println("已授权终端:")
	printGrantRows(out["grants"])
	return nil
}

func printGrantRows(value any) {
	list, _ := value.([]any)
	if len(list) == 0 {
		fmt.Println("  (无)")
		return
	}
	for _, item := range list {
		row, _ := item.(map[string]any)
		label := stringField(row, "label")
		if label == "" {
			label = "(未命名)"
		}
		// The address is the only clue to which device is knocking when several
		// terminals are on the LAN and none has been named yet.
		fmt.Printf("  %-16s %-22s %s\n", stringField(row, "id"), label, stringField(row, "ip"))
	}
}

func adminCert(ctx context.Context, c *adminClient, args []string) error {
	if _, err := c.session(ctx); err != nil {
		return err
	}
	if len(args) > 0 && args[0] == "pem" {
		return adminPrintPEM(ctx, c)
	}
	return adminShowCert(ctx, c)
}

func adminShowCert(ctx context.Context, c *adminClient) error {
	out, err := c.call(ctx, http.MethodGet, "/api/v1/settings/tls", "")
	if err != nil {
		return err
	}
	fmt.Println("证书指纹 (SHA-256):", stringField(out, "fingerprint"))
	fmt.Println("HTTPS 入口:", httpsDisplay(stringField(out, "https_addr")))
	fmt.Printf("来源: %s    自签: %v\n", stringField(out, "source"), out["self_signed"])
	fmt.Printf("有效期: %s 至 %s\n", stringField(out, "not_before"), stringField(out, "not_after"))
	fmt.Println("可访问地址 (SAN):", strings.Join(stringList(out["sans"]), ", "))
	fmt.Println("浏览器核对指纹与上面一致后再选择继续访问；手机可安装 admin cert pem 导出的证书。")
	return nil
}

func stringList(v any) []string {
	var out []string
	for _, item := range v.([]any) {
		if s, ok := item.(string); ok {
			out = append(out, s)
		}
	}
	return out
}

// adminPrintPEM writes the public certificate so it can be copied to a phone
// without a browser on the server host. The leaf is world-readable by design; only
// the neighbouring key is not, and this command never touches it.
func adminPrintPEM(ctx context.Context, c *adminClient) error {
	cfg := config.Load()
	path := filepath.Join(cfg.DataDir, "tls", "console.pem")
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("无法读取 %s：%w", path, err)
	}
	_, err = os.Stdout.Write(data)
	return err
}

func describeAdminError(err error, socket string) error {
	if errors.Is(err, os.ErrNotExist) || strings.Contains(err.Error(), "connect") ||
		strings.Contains(err.Error(), "connection refused") {
		return fmt.Errorf("无法连接 %s；服务端可能未运行（systemctl status hifihub-server）：%w", socket, err)
	}
	var ne net.Error
	if errors.As(err, &ne) && ne.Timeout() {
		return fmt.Errorf("连接 %s 超时：%w", socket, err)
	}
	return err
}
