// Command zephyr-remote is a LAN remote control for a Zephyr HiFi Kit server.
//
// It discovers the server over mDNS (_zephyr-audio._tcp, the same advertisement
// the terminal uses), reads what is playing, and drives playback through the
// server's play tier. It is deliberately a guest of the existing API: no
// management endpoint is called, so a remote can never edit sources or nodes.
//
// Two shapes share one binary:
//
//	zephyr-remote                    interactive session (discover, then prompt)
//	zephyr-remote <verb> [args]      one-shot, for scripts and cron
//
// The transport rules are not optional and are the reason this file exists:
// every mutation must carry an Origin that matches the dialled authority, a
// Sec-Fetch-Site the server accepts, and application/json, or the play tier
// answers 403 settings_same_origin_required / 415 settings_json_required before
// the handler ever runs. See internal/api/play_access.go.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"net/http"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"
	"time"

	"hifihub/server/internal/dsp"
)

// version is stamped with -X main.version by the build, matching cmd/hifihub-mcp.
var version = "0.1.0"

// defaultMode is stamped to "gui" for the double-clickable window build, so one
// source tree yields a CLI exe and a GUI exe; `zephyr-remote gui` and -gui reach
// the window from either.
var defaultMode = "cli"

func main() {
	// Signals cancel the context rather than killing the process mid-request, so
	// a watch loop exits between polls instead of leaving a torn line.
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	opts := parseFlags(os.Args[1:])
	if opts.showVersion {
		fmt.Printf("zephyr-remote %s\n", version)
		return
	}
	if opts.showHelp {
		usage()
		return
	}
	if err := run(ctx, opts); err != nil {
		// One decoration point for every verb, so a device or pairing problem reads
		// the same whether it came from a status poll or a volume write.
		fmt.Fprintln(os.Stderr, "zephyr-remote:", decorate(err))
		os.Exit(exitCode(err))
	}
}

// runOpts is the resolved command line: a verb plus the connection overrides
// that apply to every verb.
type runOpts struct {
	verb      string
	args      []string
	server    string
	addr      string
	iface     string
	window    time.Duration
	node      string
	device    string
	watch     bool
	json      bool
	noSave    bool
	noSweep   bool
	onlySweep bool
	gui       bool
	pick      bool

	showHelp    bool
	showVersion bool
}

func parseFlags(argv []string) runOpts {
	o := runOpts{verb: "", window: 2 * time.Second}
	fs := flag.NewFlagSet("zephyr-remote", flag.ContinueOnError)
	fs.Usage = usage
	fs.StringVar(&o.server, "server", envDefault("ZEPHYR_REMOTE_SERVER", ""), "server base URL or host[:port] to use instead of discovering")
	fs.StringVar(&o.addr, "addr", "", "same as -server, for scripts that already know the address")
	fs.StringVar(&o.iface, "iface", "", "restrict mDNS browsing to one interface address")
	fs.DurationVar(&o.window, "discover-window", o.window, "how long to listen for mDNS answers (retried once)")
	fs.StringVar(&o.node, "node", "", "terminal (node) id to control")
	fs.StringVar(&o.device, "device", "", "playback device key or hw name to control")
	fs.BoolVar(&o.watch, "watch", false, "keep refreshing the status after connecting")
	fs.BoolVar(&o.json, "json", false, "print raw JSON instead of a formatted panel")
	fs.BoolVar(&o.noSave, "no-save", false, "do not remember this server in the config file")
	fs.BoolVar(&o.noSweep, "no-sweep", false, "discover by mDNS only, never sweep the local /24")
	fs.BoolVar(&o.onlySweep, "sweep", false, "skip mDNS and only sweep the local /24")
	fs.BoolVar(&o.gui, "gui", envDefault("ZEPHYR_REMOTE_GUI", "") == "1", "open the graphical remote instead of the terminal")
	fs.BoolVar(&o.pick, "pick", false, "with the graphical remote, always show the server picker first")
	var showV bool
	fs.BoolVar(&showV, "v", false, "print version and exit")
	fs.BoolVar(&o.showHelp, "h", false, "show this help")
	// A verb may also arrive as the first positional argument.
	rest := parsePre(fs, argv)
	if len(rest) > 0 {
		o.verb = rest[0]
		o.args = rest[1:]
	}
	if showV {
		o.showVersion = true
	}
	if o.server == "" {
		o.server = o.addr
	}
	return o
}

// boolFlags are the switches that do not consume a following value. Everything
// else in the set takes exactly one, which is all the reordering needs to know.
var boolFlags = map[string]bool{
	"watch": true, "json": true, "no-save": true, "no-sweep": true, "sweep": true,
	"gui": true, "pick": true,
	"h": true, "v": true, "help": true,
}

// parsePre splits argv into flags and positionals by itself, then lets the flag
// package see "all flags first". Without this, "zephyr-remote status -json" would
// silently drop -json: flag.Parse stops at the first non-flag token.
// "--" still means "everything after this is a positional".
func parsePre(fs *flag.FlagSet, argv []string) []string {
	var flags, pos []string
	for i := 0; i < len(argv); i++ {
		tok := argv[i]
		if tok == "--" {
			pos = append(pos, argv[i+1:]...)
			break
		}
		if len(tok) > 1 && strings.HasPrefix(tok, "-") {
			name := strings.TrimLeft(tok, "-")
			flags = append(flags, tok)
			if strings.Contains(name, "=") {
				continue
			}
			base := name
			if j := strings.Index(base, "="); j >= 0 {
				base = base[:j]
			}
			if !boolFlags[base] && i+1 < len(argv) && !strings.HasPrefix(argv[i+1], "-") {
				i++
				flags = append(flags, argv[i])
			}
			continue
		}
		pos = append(pos, tok)
	}
	_ = fs.Parse(append(flags, pos...))
	return fs.Args()
}

func usage() {
	fmt.Print(`zephyr-remote ` + version + ` — Zephyr HiFi Kit 局域网遥控器

用法:
  zephyr-remote [选项]                    发现服务器并进入交互会话
  zephyr-remote [选项] <子命令> [参数]     单次执行后退出

子命令:
  discover          列出局域网内发现的服务器
  gui               打开图形遥控器: 发现服务器 → 选一台 → 内嵌服务端界面
  pick              同上, 但总是先显示服务器选择窗 (再配一台 / 换一台)
  connect [名称或地址]  连接并保存, 参数省略时用第一个发现结果
  status            显示正在播放、采样率与音量
  pause | resume | stop        暂停 / 继续 / 停止
  next | prev       队列下一首 / 上一首
  jump <序号>       跳到队列第 N 首 (从 0 开始)
  volume <0-100>    设置音量
  vol-up [步长] | vol-down [步长]   按步长增减音量, 默认 5
  queue             显示播放队列与模式
  mode <sequence|loop_all|loop_one|shuffle>  切换队列播放模式
  play <track_id>   直接点播某条曲目
  add <track_id>    把曲目排到队列末尾
  playlist [ls]     列出服务端播放列表
  playlist show <序号|名称|id>   查看列表内曲目
  playlist play <序号|名称|id>   把列表推送到当前终端并播放
  dsp               查看当前输出设备的 EQ/DSP 状态 (只读, 修改请在控制台)
  search <关键词>    在曲库里搜曲目, 给出可直接粘贴的 track_id
  seek <位置>        跳到指定位置, 支持 90 / 1:23 / 90000ms
  sleep [分钟]       定时停止播放, 省略分钟则取消
  nodes             列出可控制的终端
  devices           列出当前在位的播放输出设备
  pair              申请播放配对, 打印 6 位配对码并等待管理员批准
  forget            删除保存的连接配置
  discover          交互会话里重新发现服务器
  help              交互会话里显示本帮助

选项:
  -server <地址>    跳过发现, 直接用 http://host[:port]
  -node <id或别名>  指定终端 (nodes 里的序号、id 前缀或别名)
  -device <键>      指定播放设备 (device_key 或 hw 名)
  -watch            连接后持续刷新状态
  -json             输出原始 JSON
  -no-save          本次不写入配置文件
  -sweep            只用本网段扫描, 跳过 mDNS
  -no-sweep         只 mDNS, 不做网段扫描
  -gui              打开图形窗口而不是命令行 (环境变量 ZEPHYR_REMOTE_GUI=1 等效)
  -pick             图形窗口先停在服务器选择页, 即使本机已有配对记录
  -discover-window <时长>  mDNS 监听窗口, 默认 2s (无应答自动再听一次)
  -h | -v           帮助 / 版本

示例:
  zephyr-remote
  zephyr-remote -server 192.168.0.6 status
  zephyr-remote volume 40
  zephyr-remote search 周杰伦
  zephyr-remote -node moode -device hw:2,0 status
  zephyr-remote -watch
`)
}

func run(ctx context.Context, o runOpts) error {
	cfg, err := loadConfig()
	if err != nil {
		// A damaged config must not brick the tool: report once, start clean.
		fmt.Fprintln(os.Stderr, "zephyr-remote: 配置读取失败, 本次使用空配置:", err)
		cfg = &config{}
	}

	// The window is a different shape of the same session: it resolves the server,
	// the node and the device exactly as cmdSession does, then keeps asking.
	if o.gui || o.pick || o.verb == "gui" || o.verb == "pick" || (o.verb == "" && defaultMode == "gui") {
		return runGUI(ctx, o, cfg)
	}

	// The verbs that work without a server, plus the interactive default.
	switch o.verb {
	case "discover":
		return cmdDiscover(ctx, o)
	case "forget":
		if err := cfg.clearServers(); err != nil {
			return err
		}
		fmt.Println("已删除保存的连接配置:", cfg.path)
		return nil
	case "", "connect":
		return cmdSession(ctx, o, cfg)
	}

	c, err := resolveClient(ctx, o, cfg)
	if err != nil {
		return err
	}
	if !o.noSave {
		// Only the address is safe to persist at this point. -node may be an alias
		// or an id prefix and -device a bare hw name; statusTarget turns those into
		// canonical ids and remembers them, while writing the raw flags here would
		// store a value deviceFor can never match back.
		_ = cfg.touch(c.base)
	}
	return cmdOnce(ctx, c, o)
}

// cmdSession handles the two entry points that establish a server: bare run
// (interactive) and `connect`.
func cmdSession(ctx context.Context, o runOpts, cfg *config) error {
	c, err := resolveClient(ctx, o, cfg)
	if err != nil {
		return err
	}
	st, err := c.statusTarget(ctx, o.node, o.device)
	if err != nil {
		return err
	}
	if !o.noSave {
		_ = cfg.remember(c.base, st.serverName, st.nodeID, st.deviceKey)
	}
	if o.verb == "connect" {
		fmt.Printf("已连接 %s (%s)\n", st.serverName, c.base)
		if o.watch {
			return watch(ctx, c, st)
		}
		return printStatus(ctx, c, st, o.json)
	}
	// -watch is a promise about what the process does next, so it outranks the
	// interactive default: "zephyr-remote -watch" is the dashboard, not a prompt.
	if o.watch {
		return watch(ctx, c, st)
	}
	return interact(ctx, c, st, cfg, o)
}

// cmdOnce runs a single verb and reports its result.
func cmdOnce(ctx context.Context, c *client, o runOpts) error {
	switch o.verb {
	case "discover", "servers":
		return cmdDiscover(ctx, o)
	case "help", "?":
		usage()
		return nil
	case "status":
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if o.watch {
			return watch(ctx, c, st)
		}
		return printStatus(ctx, c, st, o.json)
	case "pause", "resume", "stop":
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.control(ctx, o.verb, st); err != nil {
			return err
		}
		return printStatus(ctx, c, st, o.json)
	case "next", "prev":
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.skip(ctx, o.verb, st); err != nil {
			return err
		}
		return printStatus(ctx, c, st, o.json)
	case "jump":
		n, err := argInt(o.args, 0)
		if err != nil {
			return fmt.Errorf("jump 需要一个整数序号: %w", err)
		}
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.jump(ctx, n, st); err != nil {
			return err
		}
		return printStatus(ctx, c, st, o.json)
	case "volume":
		n, err := argInt(o.args, 0)
		if err != nil {
			return fmt.Errorf("volume 需要 0..100 的整数: %w", err)
		}
		if err := setVolume(ctx, c, o, n); err != nil {
			return err
		}
		return nil
	case "vol-up", "vol-down":
		step := 5
		if len(o.args) > 0 {
			if v, err := strconv.Atoi(o.args[0]); err == nil {
				step = v
			}
		}
		return nudgeVolume(ctx, c, o, step, o.verb == "vol-up")
	case "queue":
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		q, err := c.queue(ctx, st)
		if err != nil {
			return err
		}
		return printQueue(q, o.json)
	case "mode":
		if len(o.args) == 0 {
			return errors.New("mode 需要 sequence|loop_all|loop_one|shuffle 之一")
		}
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		q, err := c.setQueueMode(ctx, o.args[0], st)
		if err != nil {
			return err
		}
		fmt.Printf("队列模式: %s\n", q.Mode)
		return nil
	case "play":
		if len(o.args) == 0 {
			return errors.New("play 需要 track_id")
		}
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.playTrack(ctx, o.args[0], st); err != nil {
			return err
		}
		return printStatus(ctx, c, st, o.json)
	case "seek":
		ms, err := parsePosition(argText(o.args, 0))
		if err != nil {
			return err
		}
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.seekNode(ctx, ms, st); err != nil {
			return err
		}
		return printStatus(ctx, c, st, o.json)
	case "sleep":
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		// "sleep" with no minutes cancels: the timer is the kind of thing you set
		// once and then want out of, and an explicit "0" would read like a bug.
		if len(o.args) == 0 {
			if err := c.cancelSleep(ctx, st); err != nil {
				return err
			}
			fmt.Println("已取消定时停止")
			return nil
		}
		minutes, err := argInt(o.args, 0)
		if err != nil {
			return fmt.Errorf("sleep 需要 1..1440 的分钟数, 或省略参数取消: %w", err)
		}
		stopAt, err := c.setSleep(ctx, minutes, st)
		if err != nil {
			return err
		}
		if stopAt > 0 {
			fmt.Printf("定时停止: %s (%s 后)\n",
				time.Unix(stopAt, 0).Format("15:04:05"),
				time.Until(time.Unix(stopAt, 0)).Truncate(time.Second))
		}
		return nil
	case "search":
		q := strings.TrimSpace(strings.Join(o.args, " "))
		if q == "" {
			return errors.New("search 需要关键词, 如: search 周杰伦")
		}
		page, err := c.searchTracks(ctx, q, 20)
		if err != nil {
			return err
		}
		if o.json {
			return dumpJSON(page)
		}
		if len(page.Items) == 0 {
			fmt.Printf("曲库里没有匹配 %q 的曲目\n", q)
			return nil
		}
		fmt.Printf("%d 条匹配 (显示前 %d):\n", page.Total, len(page.Items))
		for i, h := range page.Items {
			sub := strings.Join(compactList(h.Artist, h.Album), " / ")
			fmt.Printf("  %2d  %s", i, h.title())
			if sub != "" {
				fmt.Printf("  (%s)", sub)
			}
			if h.Track != nil && h.Track.DurationMS > 0 {
				fmt.Printf("  %s", fmtMS(int(h.Track.DurationMS)))
			}
			fmt.Println()
			if id := h.id(); id != "" {
				fmt.Printf("      play %s\n", id)
			}
		}
		fmt.Println("用 play <track_id> 直接点播, add <track_id> 排入队列")
		return nil
	case "add":
		if len(o.args) == 0 {
			return errors.New("add 需要 track_id")
		}
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.enqueue(ctx, o.args[0], st); err != nil {
			return err
		}
		q, err := c.queue(ctx, st)
		if err != nil {
			return printStatus(ctx, c, st, o.json)
		}
		return printQueue(q, o.json)
	case "playlist":
		return cmdPlaylist(ctx, c, o)
	case "dsp":
		return cmdDSP(ctx, c, o)
	case "nodes":
		return cmdNodes(ctx, c, o.json)
	case "devices":
		return cmdDevices(ctx, c, o)
	case "pair":
		return cmdPair(ctx, c)
	}
	usage()
	return fmt.Errorf("未知子命令 %q", o.verb)
}

func (o runOpts) dopts() discoverOpts {
	return discoverOpts{iface: o.iface, window: o.window, noSweep: o.noSweep, onlySweep: o.onlySweep}
}

func cmdDiscover(ctx context.Context, o runOpts) error {
	found, err := discover(ctx, discoverOpts{iface: o.iface, window: o.window, noSweep: o.noSweep, onlySweep: o.onlySweep})
	if err != nil {
		fmt.Fprintln(os.Stderr, "zephyr-remote: 发现提示:", err)
	}
	if len(found) == 0 {
		fmt.Println("未发现 Zephyr 服务器。可直接指定: zephyr-remote -server <ip>")
		fmt.Println("不确定地址时：在服务端管理控制台打开 设置 → 管理员与偏好 → 「怎么连接」卡，上面列出了手机与平板可访问的全部地址和配对二维码。")
		return nil
	}
	// The progress notes in discover go to stderr, so -json stays parseable.
	if o.json {
		type serverJSON struct {
			Name     string `json:"name"`
			Base     string `json:"base"`
			NodeID   string `json:"node_id,omitempty"`
			Version  string `json:"version,omitempty"`
			PlayGate bool   `json:"play_gate"`
		}
		out := make([]serverJSON, 0, len(found))
		for _, s := range found {
			out = append(out, serverJSON{
				Name: s.name, Base: s.base, NodeID: s.nodeID,
				Version: s.version, PlayGate: s.playGate,
			})
		}
		return dumpJSON(out)
	}
	for _, s := range found {
		line := fmt.Sprintf("%-24s %s", s.name, s.base)
		if s.nodeID != "" {
			line += "  id=" + s.nodeID
		}
		if s.version != "" {
			line += "  v" + s.version
		}
		if s.playGate {
			line += "  play_gate"
		}
		fmt.Println(line)
	}
	return nil
}

func cmdNodes(ctx context.Context, c *client, asJSON bool) error {
	ns, err := c.nodes(ctx)
	if err != nil {
		return err
	}
	if asJSON {
		return dumpJSON(ns)
	}
	for _, n := range ns {
		mark := " "
		if n.Playing {
			mark = ">"
		}
		fmt.Printf("%s %-40s %-10s %-8s %s\n", mark, n.NodeID, n.Alias, n.Status, n.Arch)
	}
	return nil
}

func cmdDevices(ctx context.Context, c *client, o runOpts) error {
	st, err := c.statusTarget(ctx, o.node, o.device)
	if err != nil {
		return err
	}
	// The play endpoint is the only view a guest gets: it lists what the terminal
	// reports and, separately, which of those the operator activated.
	s, err := c.playStatus(ctx, st)
	if err != nil {
		return err
	}
	fmt.Printf("终端 %s 连接: %v  已激活设备:\n", st.nodeID, s.Connected)
	for _, d := range s.PlayDevices {
		fmt.Printf("  %-10s %-16s 在位=%-5v 在线=%-5v 音量=%d\n", d.HW, d.Name, d.Present, d.Online, d.Volume)
	}
	if len(s.Devices) > 0 {
		fmt.Println("终端上报的输出 (需先在终端中心激活):", strings.Join(s.Devices, ", "))
	}
	return nil
}

// cmdPair walks the play pairing handshake. It is needed only when the server
// runs with HIFIHUB_PLAY_PAIRING=1; otherwise the private-LAN rule in
// requestScope already grants playback.
func cmdPair(ctx context.Context, c *client) error {
	sess, err := c.session(ctx)
	if err != nil {
		return err
	}
	if sess.Play {
		fmt.Println("当前已具备播放授权, 无需配对。")
		return nil
	}
	code, err := c.requestPair(ctx)
	if err != nil {
		return err
	}
	fmt.Printf("配对码: %s\n请在服务端的播放授权页输入一次, 等待批准...\n", code)
	deadline := time.Now().Add(pairPollTimeout)
	for time.Now().Before(deadline) {
		select {
		case <-ctx.Done():
			// The poll context is already dead here, so the withdrawal gets its own.
			cctx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
			_ = c.cancelPair(cctx)
			cancel()
			return ctx.Err()
		case <-time.After(2 * time.Second):
		}
		state, err := c.pollPair(ctx)
		if err != nil {
			return err
		}
		switch state {
		case "granted":
			// The grant arrives as a Set-Cookie on the poll; keeping its value is
			// what survives a restart, since the server stores only its digest.
			if c.cfg != nil && !c.noSave {
				_ = c.cfg.saveCookie(c.base, c.playCookie())
			}
			fmt.Println("已获播放授权, 凭据已保存。")
			return nil
		case "pending":
			fmt.Print(".")
		case "expired":
			return errors.New("配对请求已过期, 请重试 pair")
		}
	}
	fmt.Println()
	_ = c.cancelPair(ctx)
	return errors.New("等待配对超时")
}

// --- playlists (T18) ---

// matchPlaylist resolves what a human got out of `playlist ls`: the row index,
// the exact id, the exact name, an id prefix, or a name that matches exactly
// once. An ambiguous substring deliberately fails instead of guessing.
func matchPlaylist(rows []playlistRow, arg string) (string, bool) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", false
	}
	if n, err := strconv.Atoi(arg); err == nil && n >= 0 && n < len(rows) {
		return rows[n].ID, true
	}
	// A numeric argument that is not a row index is a mistake, not a name:
	// falling through would let a typo silently control another list.
	if _, err := strconv.Atoi(arg); err == nil {
		return "", false
	}
	for _, p := range rows {
		if p.ID == arg {
			return p.ID, true
		}
	}
	for _, p := range rows {
		if strings.EqualFold(p.Name, arg) {
			return p.ID, true
		}
	}
	// Prefix/substring guesses only count when exactly one row matches: two
	// "pl-" ids or two names sharing the fragment must ask, not guess.
	id, hits := "", 0
	for _, p := range rows {
		if strings.HasPrefix(p.ID, arg) {
			id, hits = p.ID, hits+1
		}
	}
	if hits == 1 {
		return id, true
	}
	lower := strings.ToLower(arg)
	id, hits = "", 0
	for _, p := range rows {
		if strings.Contains(strings.ToLower(p.Name), lower) {
			id, hits = p.ID, hits+1
		}
	}
	if hits == 1 {
		return id, true
	}
	return "", false
}

func cmdPlaylist(ctx context.Context, c *client, o runOpts) error {
	sub := strings.ToLower(argText(o.args, 0))
	switch sub {
	case "", "ls", "list":
		rows, err := c.listPlaylists(ctx)
		if err != nil {
			return err
		}
		if o.json {
			return dumpJSON(rows)
		}
		if len(rows) == 0 {
			fmt.Println("还没有播放列表 (在服务端控制台创建)。")
			return nil
		}
		for i, p := range rows {
			fmt.Printf("  %2d  %-28s %3d 首", i, fallback(p.Name, p.ID), p.Count)
			if p.UpdatedAt > 0 {
				fmt.Printf("  %s", time.Unix(p.UpdatedAt, 0).Format("2006-01-02 15:04"))
			}
			fmt.Println()
		}
		fmt.Println("用 playlist show <序号|名称> 查看曲目, playlist play <序号|名称> 推送播放")
		return nil
	case "show", "play":
		arg := strings.TrimSpace(strings.Join(o.args[1:], " "))
		if arg == "" {
			return fmt.Errorf("playlist %s 需要列表 (序号、名称或 id), 先看 playlist ls", sub)
		}
		rows, err := c.listPlaylists(ctx)
		if err != nil {
			return err
		}
		id, ok := matchPlaylist(rows, arg)
		if !ok {
			return fmt.Errorf("没有匹配 %q 的播放列表, 用 playlist ls 查看", arg)
		}
		d, err := c.getPlaylist(ctx, id)
		if err != nil {
			return err
		}
		if sub == "show" {
			if o.json {
				return dumpJSON(d)
			}
			printPlaylist(d)
			return nil
		}
		st, err := c.statusTarget(ctx, o.node, o.device)
		if err != nil {
			return err
		}
		if err := c.pushPlaylist(ctx, id, st); err != nil {
			return err
		}
		fmt.Printf("已推送播放列表 %s (%d 首)\n", fallback(d.Name, d.ID), len(d.Items))
		return printStatus(ctx, c, st, o.json)
	}
	return errors.New("playlist 需要子命令 ls | show <列表> | play <列表>")
}

func printPlaylist(d playlistDetail) {
	fmt.Printf("%s — %d 首\n", fallback(d.Name, d.ID), len(d.Items))
	for i, t := range d.Items {
		fmt.Printf("  %2d  %s", i, fallback(t.Title, "(未知曲目) "+t.TrackID))
		if sub := strings.Join(compactList(t.Artist, t.Album), " / "); sub != "" {
			fmt.Printf("  (%s)", sub)
		}
		if t.DurationMS > 0 {
			fmt.Printf("  %s", fmtMS(t.DurationMS))
		}
		if t.Missing {
			fmt.Print("  [已丢失]")
		} else if !t.Decodable {
			fmt.Print("  [不可解码]")
		}
		fmt.Println()
	}
	if len(d.Items) > 0 {
		fmt.Printf("用 playlist play %s 推送到当前终端\n", fallback(d.Name, d.ID))
	}
}

// --- dsp read view (T18) ---

// cmdDSP renders the active EQ curve read-only. Writes stay adminScope on the
// server, so this verb never posts: it exists to answer "is DSP actually on?".
func cmdDSP(ctx context.Context, c *client, o runOpts) error {
	st, err := c.statusTarget(ctx, o.node, o.device)
	if err != nil {
		return err
	}
	if st.deviceHW == "" {
		return errors.New("dsp 需要设备的 hw 名: 用 -device hw:x,y 指定 (devices 可列出)")
	}
	d, err := c.deviceDSP(ctx, st)
	if err != nil {
		return err
	}
	if o.json {
		return dumpJSON(d)
	}
	preset := ""
	if vs, err := c.dspPresets(ctx); err == nil {
		for _, v := range vs {
			if v.ID == d.Preset {
				preset = fallback(v.NameZH, v.NameEN)
			}
		}
	}
	state := "关闭"
	if d.Enabled {
		state = "启用"
	}
	fmt.Printf("终端 %s · 设备 %s — EQ %s\n", st.nodeID, st.deviceHW, state)
	if d.Bypass {
		fmt.Println("  当前会话旁通 (bit-perfect 或未进入解码链)")
	}
	mode := fallback(d.Mode, "graphic")
	fmt.Printf("  模式: %s  前级: %+.1f dB", mode, d.Preamp)
	if d.Preset != "" {
		if preset != "" && preset != d.Preset {
			fmt.Printf("  预设: %s (%s)", preset, d.Preset)
		} else {
			fmt.Printf("  预设: %s", d.Preset)
		}
	}
	fmt.Println()
	if mode == "peq" || len(d.Bands) == 0 {
		if len(d.PEQ) == 0 {
			fmt.Println("  无 PEQ 滤波器")
			return nil
		}
		fmt.Printf("  PEQ %d 段:\n", len(d.PEQ))
		for i, b := range d.PEQ {
			fmt.Printf("    %2d  %-10s %8.1f Hz  %+5.1f dB  Q %.2f\n", i, fallback(b.Type, "peaking"), b.Freq, b.Gain, b.Q)
		}
		return nil
	}
	n := min(len(d.Bands), len(dsp.BandCenters))
	for i := 0; i < n; i += 4 {
		fmt.Printf("    ")
		for j := i; j < min(i+4, n); j++ {
			fmt.Printf("%6.0fHz %+5.1fdB  ", dsp.BandCenters[j], d.Bands[j])
		}
		fmt.Println()
	}
	return nil
}

// --- helpers ---

func setVolume(ctx context.Context, c *client, o runOpts, n int) error {
	if n < 0 || n > 100 {
		return errors.New("volume 须在 0..100")
	}
	st, err := c.statusTarget(ctx, o.node, o.device)
	if err != nil {
		return err
	}
	if err := c.setVolume(ctx, n, st); err != nil {
		return err
	}
	fmt.Printf("音量: %d\n", n)
	return nil
}

// nudgeVolume reads first, then writes, because the server has no relative
// volume verb and a blind ±5 would fight with the console's own slider.
func nudgeVolume(ctx context.Context, c *client, o runOpts, step int, up bool) error {
	st, err := c.statusTarget(ctx, o.node, o.device)
	if err != nil {
		return err
	}
	s, err := c.playStatus(ctx, st)
	if err != nil {
		return err
	}
	n := s.Volume + step
	if !up {
		n = s.Volume - step
	}
	if n < 0 {
		n = 0
	}
	if n > 100 {
		n = 100
	}
	if err := c.setVolume(ctx, n, st); err != nil {
		return err
	}
	fmt.Printf("音量: %d (原 %d)\n", n, s.Volume)
	return nil
}

func argInt(args []string, i int) (int, error) {
	if len(args) <= i {
		return 0, errors.New("缺少参数")
	}
	return strconv.Atoi(args[i])
}

// argText is argInt's sibling for string arguments.
func argText(args []string, i int) string {
	if len(args) <= i {
		return ""
	}
	return args[i]
}

// parsePosition turns what a person would type into milliseconds. A bare number
// is seconds because that is what the panel's "3:12 / 5:40" line invites; "ms"
// and "1:23" are accepted for the cases where the exact position matters.
func parsePosition(s string) (int, error) {
	s = strings.TrimSpace(strings.ToLower(s))
	if s == "" {
		return 0, errors.New("seek 需要位置, 如 90、1:23 或 90000ms")
	}
	if strings.Contains(s, ":") {
		parts := strings.Split(s, ":")
		if len(parts) > 3 {
			return 0, fmt.Errorf("无法解析位置 %q", s)
		}
		total := 0
		for _, p := range parts {
			n, err := strconv.Atoi(strings.TrimSpace(p))
			if err != nil || n < 0 {
				return 0, fmt.Errorf("无法解析位置 %q", s)
			}
			total = total*60 + n
		}
		return total * 1000, nil
	}
	if strings.HasSuffix(s, "ms") {
		n, err := strconv.Atoi(strings.TrimSpace(strings.TrimSuffix(s, "ms")))
		if err != nil || n < 0 {
			return 0, fmt.Errorf("无法解析位置 %q", s)
		}
		return n, nil
	}
	n, err := strconv.Atoi(s)
	if err != nil || n < 0 {
		return 0, fmt.Errorf("无法解析位置 %q", s)
	}
	return n * 1000, nil
}

func dumpJSON(v any) error {
	enc := json.NewEncoder(os.Stdout)
	enc.SetIndent("", "  ")
	return enc.Encode(v)
}

func envDefault(k, def string) string {
	if v := strings.TrimSpace(os.Getenv(k)); v != "" {
		return v
	}
	return def
}

// exitCode separates "you need to pair" from ordinary failures so a script can
// branch on it without matching Chinese message text.
func exitCode(err error) int {
	var ae *apiError
	if errors.As(err, &ae) && ae.Status == http.StatusUnauthorized {
		return 2
	}
	if errors.Is(err, context.Canceled) {
		return 130
	}
	return 1
}
