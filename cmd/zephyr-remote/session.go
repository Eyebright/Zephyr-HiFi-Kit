package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"time"
)

// target is the pair a remote actually controls: which terminal, which output on
// it. The server scopes almost every play endpoint by (node, device_key), so
// these two are the session's identity and the only state a verb needs.
type target struct {
	nodeID     string
	nodeAlias  string
	deviceKey  string
	deviceHW   string
	serverName string
}

// statusTarget resolves the requested node and device against the live fleet.
//
// Resolution order is explicit override, then the saved session, then a pick
// that is almost certainly what the user means: the terminal that is currently
// playing, else the one online. A device hint may be given as a full device_key
// or as a bare hw name, because the console shows only the hw name.
func (c *client) statusTarget(ctx context.Context, node, device string) (target, error) {
	// Read and write the same config object. Loading a second copy here meant a
	// remembered device could be dropped from one copy and re-saved from the
	// other, so the stale value survived every run.
	cfg := c.cfg
	if cfg == nil {
		var err error
		cfg, err = loadConfig()
		if err != nil || cfg == nil {
			cfg = &config{Version: configVersion}
		}
	}
	st := target{serverName: c.name}
	nodes, err := c.nodes(ctx)
	if err != nil {
		return st, err
	}
	if len(nodes) == 0 {
		return st, errors.New("服务端还没有可控制的终端, 请先在终端中心接入一个播放器")
	}

	switch {
	case node != "":
		// A user types the alias the console shows, not a 36-character id, so the
		// flag goes through the same matcher as `use`. An argument that matches
		// nothing is passed through untouched: the server's unknown-node error is
		// a better answer than silently controlling something else.
		if id, ok := matchNode(nodes, node); ok {
			st.nodeID = id
		} else {
			st.nodeID = node
		}
	case cfg.nodeFor(c.base) != "":
		st.nodeID = cfg.nodeFor(c.base)
	default:
		st.nodeID = pickNode(nodes)
	}
	for _, n := range nodes {
		if n.NodeID == st.nodeID {
			st.nodeAlias = n.Alias
			break
		}
	}
	if st.nodeAlias == "" {
		st.nodeAlias = st.nodeID
	}

	fromSaved := false
	if device == "" {
		device = cfg.deviceFor(c.base, st.nodeID)
		fromSaved = device != ""
	}
	deviceToSave := device
	if device != "" {
		st.deviceKey = resolveDeviceKey(st.nodeID, device)
		st.deviceHW = hwOfDeviceKey(st.deviceKey)
		// A remembered output goes stale the moment the DAC is unplugged, the
		// terminal is reactivated, or its audio session drops. Then every
		// device-scoped call fails, including the plain status read, so the panel
		// would be replaced by an error the user cannot act on. One probe settles it:
		// a saved pick that no longer resolves is forgotten and the session falls
		// back to the server's own default; an explicit -device is still used for
		// this command, because there the refusal is the answer that was asked for,
		// but it is not remembered as tomorrow's default.
		if _, err := c.playStatus(ctx, st); err != nil {
			var ae *apiError
			if errors.As(err, &ae) {
				deviceToSave = ""
				if fromSaved {
					st.deviceKey, st.deviceHW = "", ""
					if c.cfg != nil && !c.noSave {
						_ = c.cfg.clearDevice(c.base, st.nodeID)
					}
				}
			}
		}
	}
	// Persist what the resolution settled on, so the next launch opens on this
	// terminal instead of re-picking one that happens to be playing. Saving an
	// empty key still rewrites the row, which is how a value deviceFor rejected
	// gets erased rather than re-read on every start.
	if c.cfg != nil && !c.noSave {
		key := ""
		if deviceToSave != "" {
			key = resolveDeviceKey(st.nodeID, deviceToSave)
		}
		_ = c.cfg.remember(c.base, c.name, st.nodeID, key)
	}
	return st, nil
}

// pickNode prefers a playing terminal so the remote lands on the thing the user
// can hear, then any online one. Status is the agent's liveness field; the
// synthetic local node is online only when the host has audio of its own.
func pickNode(nodes []nodeView) string {
	for _, n := range nodes {
		if n.Playing {
			return n.NodeID
		}
	}
	for _, n := range nodes {
		if n.Status == "online" {
			return n.NodeID
		}
	}
	return nodes[0].NodeID
}

// resolveDeviceKey accepts the two spellings a user has: the opaque device_key
// from the status payload, or the ALSA name shown in the picker.
func resolveDeviceKey(nodeID, device string) string {
	device = strings.TrimSpace(device)
	if strings.HasPrefix(device, nodeID+"::") {
		return device
	}
	return nodeID + "::" + device
}

func hwOfDeviceKey(key string) string {
	if i := strings.LastIndex(key, "::"); i >= 0 {
		return key[i+2:]
	}
	return key
}

// decorate keeps the server's own error text but adds the one piece of context a
// LAN user actually needs: an unreachable host is almost always a wrong address
// or a sleeping server, not an API problem.
func decorate(err error) error {
	var ae *apiError
	if errors.As(err, &ae) {
		switch ae.Code {
		case "play_pairing_required":
			return fmt.Errorf("%w\n服务端开启了播放配对, 先运行: zephyr-remote pair", err)
		case "settings_cross_origin_denied", "settings_same_origin_required":
			return fmt.Errorf("%w\n地址与 Origin 不匹配, 请用发现结果里的完整地址 (-server %s)", err, "http://<ip>")
		case "settings_secure_context_required", "settings_login_required":
			return fmt.Errorf("%w\n该接口属于管理层, 遥控器不使用它", err)
		}
		// The device family means the remote is authorized and the terminal just has
		// no such output right now — a different conversation from pairing.
		if ae.playbackBlocked() {
			return fmt.Errorf("%w\n用 devices 看在位输出, 用 -device <hw> 指定; 激活设备要在服务端终端中心完成, 遥控器无权代做", err)
		}
	}
	return err
}

// watch refreshes the panel until cancelled. One second matches the console's
// player-bar poll, which is the rate the server's own position extrapolation was
// designed for; the extrapolation in elapsedMS fills the gaps between polls.
func watch(ctx context.Context, c *client, st target) error {
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	// Clearing the screen only makes sense on a terminal; in a pipe it would
	// smear control codes into the log someone is collecting.
	clear := ""
	if fi, err := os.Stdout.Stat(); err == nil && fi.Mode()&os.ModeCharDevice != 0 {
		clear = "\x1b[2J\x1b[H"
	}
	for {
		if clear != "" {
			fmt.Print(clear)
		}
		if err := printStatus(ctx, c, st, false); err != nil {
			fmt.Fprintln(os.Stderr, "zephyr-remote:", err)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-tick.C:
		}
	}
}

// interact is the line-based session. Raw keystroke handling would need a
// console-mode dependency and behaves badly over SSH on Windows, so commands are
// typed: the same binary then works in cmd, PowerShell and a pipe.
func interact(ctx context.Context, c *client, st target, cfg *config, o runOpts) error {
	if err := printStatus(ctx, c, st, false); err != nil {
		fmt.Fprintln(os.Stderr, "zephyr-remote:", err)
	}
	fmt.Printf("\n已连接 %s (%s) · 终端 %s\n输入 ? 看命令, q 退出\n", c.name, c.base, st.nodeAlias)
	in := bufio.NewScanner(os.Stdin)
	in.Buffer(make([]byte, 1<<16), 1<<20)
	for {
		fmt.Print("> ")
		if !in.Scan() {
			return nil
		}
		line := strings.TrimSpace(in.Text())
		if line == "" {
			continue
		}
		fields := strings.Fields(line)
		cmd, args := fields[0], fields[1:]
		if cmd == "q" || cmd == "quit" || cmd == "exit" {
			return nil
		}
		// Ctrl-C during a read leaves the scanner; check the context each turn so
		// an interrupt exits even while the session is idle.
		if ctx.Err() != nil {
			return nil
		}
		// "use" is session-local: it re-points this run at another terminal and is
		// the one command that has to change st rather than just issue a request.
		if cmd == "use" {
			ns, err := c.nodes(ctx)
			if err != nil {
				fmt.Fprintln(os.Stderr, "zephyr-remote:", err)
				continue
			}
			pick, ok := chooseNode(ns, args)
			if !ok {
				fmt.Println("没有匹配的终端, 可用: use <序号|node_id 前缀|别名>")
				continue
			}
			st.nodeID = pick
			st.deviceKey = ""
			o.node = pick
			o.device = ""
			st, err = c.statusTarget(ctx, o.node, o.device)
			if err != nil {
				fmt.Fprintln(os.Stderr, "zephyr-remote:", err)
				continue
			}
			fmt.Printf("已切换到终端 %s\n", st.nodeAlias)
			continue
		}
		verb := cmd
		o.verb = verb
		o.args = args
		if err := cmdOnce(ctx, c, o); err != nil {
			fmt.Fprintln(os.Stderr, "zephyr-remote:", decorate(err))
		}
		if !o.noSave {
			_ = cfg.remember(c.base, c.name, st.nodeID, st.deviceKey)
		}
	}
}

// printStatus renders one snapshot. It is also what a script sees with -json, so
// the fetch and the format stay separate.
func printStatus(ctx context.Context, c *client, st target, asJSON bool) error {
	s, err := c.playStatus(ctx, st)
	if err != nil {
		return err
	}
	if asJSON {
		return dumpJSON(s)
	}
	fmt.Print(renderStatus(c, st, s))
	return nil
}

func renderStatus(c *client, st target, s playStatus) string {
	var b strings.Builder
	fmt.Fprintf(&b, "服务器 %s  (%s)\n", c.name, c.base)
	dev := st.deviceHW
	if dev == "" {
		dev = s.ConfiguredDevice
	}
	if dev == "" {
		dev = "-"
	}
	fmt.Fprintf(&b, "终端   %s  [%s]  设备 %s\n", st.nodeAlias, s.NodeID[:min(12, len(s.NodeID))], dev)
	fmt.Fprintf(&b, "状态   %s", stateLabel(s))
	if s.Connected {
		fmt.Fprint(&b, "  · 终端在线")
	} else {
		fmt.Fprint(&b, "  · 终端未连接")
	}
	fmt.Fprintf(&b, "  音量 %d%%\n", s.Volume)

	title := fallback(s.Title, "(无曲目)")
	fmt.Fprintf(&b, "曲目   %s\n", title)
	if sub := strings.Join(compactList(s.Artist, s.Album), " — "); sub != "" {
		fmt.Fprintf(&b, "        %s\n", sub)
	}
	if s.DurationMS > 0 || s.Rate > 0 {
		fmt.Fprintf(&b, "进度   %s / %s\n", fmtMS(s.elapsedMS()), fmtMS(s.DurationMS))
	}
	if line := formatAudio(s); line != "" {
		fmt.Fprintf(&b, "音频   %s\n", line)
	}
	if s.SleepStopAt > 0 {
		left := time.Until(time.Unix(s.SleepStopAt, 0))
		if left > 0 {
			fmt.Fprintf(&b, "定时   剩余 %s\n", left.Truncate(time.Second))
		}
	}
	if !s.Connected {
		fmt.Fprint(&b, "        终端离线, 控制指令不会被执行\n")
		return b.String()
	}
	// An activated device the terminal no longer reports is the most common reason
	// a fully authorized control call still fails, so name it before the user goes
	// looking for a pairing problem.
	if d := s.matchDevice(st.deviceKey); d != nil && !d.Present {
		fmt.Fprintf(&b, "        设备 %s 未在终端上报列表中, 播放控制会被拒绝\n", d.HW)
	}
	return b.String()
}

// stateLabel names the ZAT session state. "authenticated" and "ready" are shown
// as-is-ish because they mean the terminal is connected but nothing has been
// pushed yet, which is exactly the case a remote user needs to distinguish from
// "paused with a track loaded".
func stateLabel(s playStatus) string {
	switch {
	case s.Playing:
		return "播放中"
	case s.State == "paused":
		return "已暂停"
	case s.State == "stopped":
		return "已停止"
	case s.State == "authenticated", s.State == "ready":
		return "已连接待播"
	case s.State == "idle", s.State == "":
		return "空闲"
	default:
		return s.State
	}
}

// formatAudio reports what the transport is actually doing: the console shows
// this because resampling and DSD mode changes the sound, and a remote that
// hides it would mislead.
func formatAudio(s playStatus) string {
	var bits []string
	if s.Codec != "" {
		bits = append(bits, strings.ToUpper(s.Codec))
	}
	if r := s.SourceRate; r > 0 {
		khz := float64(r) / 1000
		bits = append(bits, fmt.Sprintf("%.1fkHz", khz))
	}
	if s.SourceBits > 0 {
		bits = append(bits, fmt.Sprintf("%dbit", s.SourceBits))
	}
	if s.Channels > 0 && s.Channels != 2 {
		bits = append(bits, fmt.Sprintf("%dch", s.Channels))
	}
	switch {
	case s.MQA:
		bits = append(bits, "MQA")
	case s.DoP:
		bits = append(bits, "DoP")
	}
	// The conversion disclosure comes first: the terminal's own bit-perfect verdict describes
	// its DAC write, and a stream the server converted through ffmpeg is not bit-perfect even
	// when an older server still reports both flags. Same wording as the console badge.
	if s.Converted {
		bits = append(bits, "已转换")
	} else if s.BitPerfect {
		bits = append(bits, "位完美")
	}
	if s.Underruns > 0 {
		bits = append(bits, fmt.Sprintf("欠载%d", s.Underruns))
	}
	return strings.Join(bits, " ")
}

// chooseNode accepts the three ways a user names a terminal: the index shown by
// `nodes`, an id prefix, or an alias.
func chooseNode(nodes []nodeView, args []string) (string, bool) {
	if len(args) == 0 {
		for i, n := range nodes {
			fmt.Printf("  %d) %s  %s [%s]\n", i, n.Alias, n.Status, n.NodeID)
		}
		return "", false
	}
	return matchNode(nodes, args[0])
}

// matchNode is chooseNode's lookup without the listing side effect, so the
// `-node` flag can resolve an alias before any request is made.
func matchNode(nodes []nodeView, arg string) (string, bool) {
	arg = strings.TrimSpace(arg)
	if arg == "" {
		return "", false
	}
	if i, err := strconv.Atoi(arg); err == nil && i >= 0 && i < len(nodes) {
		return nodes[i].NodeID, true
	}
	for _, n := range nodes {
		if n.NodeID == arg || strings.HasPrefix(n.NodeID, arg) || strings.EqualFold(n.Alias, arg) {
			return n.NodeID, true
		}
	}
	for _, n := range nodes {
		if strings.Contains(strings.ToLower(n.Alias), strings.ToLower(arg)) {
			return n.NodeID, true
		}
	}
	return "", false
}

func printQueue(q queueState, asJSON bool) error {
	if asJSON {
		return dumpJSON(q)
	}
	fmt.Printf("终端 %s · 设备 %s · 模式 %s · 游标 %d\n", q.NodeID, hwOfDeviceKey(q.DeviceKey), q.Mode, q.Position)
	if len(q.Tracks) == 0 {
		fmt.Println("队列为空")
		return nil
	}
	for i, t := range q.Tracks {
		mark := " "
		if i == q.Position {
			mark = ">"
		}
		name := fallback(t.Title, t.TrackID)
		sub := strings.Join(compactList(t.Artist, t.Album), " / ")
		fmt.Printf("%s %2d  %-4s %s", mark, i, fmtMS(t.DurationMS), name)
		if sub != "" {
			fmt.Printf("  (%s)", sub)
		}
		fmt.Println()
	}
	return nil
}

// selectedDevice finds the entry for a device_key, or the single activated one
// when the remote did not pick a device and the server resolved it itself.
func (s *playStatus) matchDevice(key string) *playDevice {
	for i := range s.PlayDevices {
		if s.PlayDevices[i].DeviceKey == key || (key == "" && s.PlayDevices[i].HW == s.ConfiguredDevice) {
			return &s.PlayDevices[i]
		}
	}
	if key == "" && len(s.PlayDevices) == 1 {
		return &s.PlayDevices[0]
	}
	return nil
}

func fallback(s, def string) string {
	if strings.TrimSpace(s) == "" {
		return def
	}
	return s
}

func compactList(items ...string) []string {
	out := make([]string, 0, len(items))
	for _, s := range items {
		if s = strings.TrimSpace(s); s != "" {
			out = append(out, s)
		}
	}
	return out
}

func fmtMS(ms int) string {
	if ms <= 0 {
		return "0:00"
	}
	total := ms / 1000
	h := total / 3600
	m := (total % 3600) / 60
	s := total % 60
	if h > 0 {
		return fmt.Sprintf("%d:%02d:%02d", h, m, s)
	}
	return fmt.Sprintf("%d:%02d", m, s)
}
