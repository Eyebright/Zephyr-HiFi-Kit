package update

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"hifihub/server/internal/domain"
)

// FleetReport is the convergence snapshot rendered by the console.
type FleetReport struct {
	Target   string                   `json:"target"`
	Ring     int                      `json:"ring"`
	RingSize int                      `json:"ring_size"`
	Policy   domain.FleetUpdatePolicy `json:"policy"`
	Nodes    []domain.NodeUpdateState `json:"nodes"`
	Counts   map[string]int           `json:"counts"`
	// TargetSource names where the per-node targets came from: "server" when no
	// release matrix is available and terminals follow this server's version,
	// "manifest" when the signed channel's compatibility window chose them.
	TargetSource string `json:"target_source,omitempty"`
	// AndroidChannel is the APK version the followed channel publishes, reported
	// alongside the locally published one so an operator sees a version that still
	// has to be copied into /dl/ before terminals can confirm it.
	AndroidChannel string `json:"android_channel,omitempty"`
}

var fleetArchs = map[string]bool{"amd64": true, "arm64": true, "armhf": true}

const (
	FlavorManagement = "management"
	FlavorAudio      = "audio"
	FormatDeb        = "deb"
	FormatTarGz      = "tar.gz"
)

// debName keeps the historical management filename and adds an explicit audio
// suffix so one /dl/ directory can serve both build flavors.
func debName(version, arch, flavor string) string {
	if flavor == FlavorAudio {
		return fmt.Sprintf("hifihub-agent_%s_%s_audio.deb", version, arch)
	}
	return fmt.Sprintf("hifihub-agent_%s_%s.deb", version, arch)
}

// tarGzName mirrors debName for non-Debian systemd terminals that install the
// static tar.gz package under /usr/local/bin.
func tarGzName(version, arch, flavor string) string {
	if flavor == FlavorAudio {
		return fmt.Sprintf("hifihub-agent_%s_linux_%s_audio.tar.gz", version, arch)
	}
	return fmt.Sprintf("hifihub-agent_%s_linux_%s.tar.gz", version, arch)
}

// agentPackageName picks the /dl/ filename for a node. Empty or deb means the
// historical deb path; only an explicitly reported tar.gz capability selects the
// non-Debian package, so legacy agents keep upgrading unchanged.
func agentPackageName(version, arch, flavor, format string) string {
	if format == FormatTarGz {
		return tarGzName(version, arch, flavor)
	}
	return debName(version, arch, flavor)
}

// FleetStatus computes the convergence snapshot without issuing commands.
func (s *Service) FleetStatus() FleetReport { return s.fleetTick(context.Background(), true, false) }

// Converge forces one immediate convergence pass (ignores retry backoff).
func (s *Service) Converge(ctx context.Context) FleetReport { return s.fleetTick(ctx, false, true) }

func (s *Service) fleetTick(ctx context.Context, dryRun, force bool) FleetReport {
	s.mu.Lock()
	policy := s.policy
	ring := s.ring
	target := s.opt.Current
	s.mu.Unlock()

	rep := FleetReport{Target: target, Policy: policy, Nodes: []domain.NodeUpdateState{}, Counts: map[string]int{}}
	if s.plan != nil {
		rep.TargetSource = SourceManifest
	} else {
		rep.TargetSource = "server"
	}
	ns, err := s.nodes.List()
	if err != nil {
		return rep
	}
	sums := readDistSums(s.opt.DistDir)
	androidVer, androidOK := s.publishedAndroidVersion()
	if t, ok := s.channelAndroid(); ok {
		rep.AndroidChannel = t.Version
	}
	rows := s.loadRows()
	now := time.Now().Unix()
	// Android terminals upgrade through a user-confirmed APK, not the deb ring, so
	// they are tracked for reporting but never counted as convergence participants.
	androidIDs := map[string]bool{}

	for _, n := range ns {
		if n.Local {
			// The host row is this very process: there is no agent to upgrade, and
			// listing it would make the server look like a terminal that converged
			// by itself. Its self-update lives in the server-update panel.
			continue
		}
		row := rows[n.NodeID]
		row.NodeID = n.NodeID
		row.Current = n.AgentVersion
		// The matrix, when the feed carries one, decides what this terminal runs:
		// the newest agent whose server window contains the version running here.
		nodeTarget := target
		if s.plan != nil && n.Arch != "android" {
			nodeTarget = s.nodeTarget(n)
		}
		row.Target = nodeTarget
		// Derived per-tick fields are recomputed from scratch below so a terminal that
		// changed state since the last pass does not carry a stale stage or version.
		row.Stage = ""
		row.AvailableVersion = ""
		pkg := agentPackageName(nodeTarget, n.Arch, n.BuildFlavor, n.UpgradeFormat)
		switch {
		case n.Status != domain.NodeOnline:
			row.State = "offline"
			row.Detail = "终端离线，回连后自动继续"
		case !n.Authorized:
			row.State = "unsupported"
			row.Detail = "终端未授权，先在控制台授权该终端"
		case n.Arch == "android":
			androidIDs[n.NodeID] = true
			// Android upgrades are user-confirmed in-app; convergence never pushes an
			// APK. Report the published manifest against the version the terminal last
			// heartbeated so the console can show "已发布 x.y.z 待用户确认".
			switch {
			case !androidOK:
				row.State = "unsupported"
				row.Detail = "服务端未发布安卓升级包"
			case androidVersionAhead(androidVer, n.AgentVersion):
				row.State = "await_confirm"
				row.AvailableVersion = androidVer
				row.Detail = fmt.Sprintf("已发布 %s，等待用户在终端确认升级", androidVer)
			default:
				row.State = "converged"
				row.Detail = ""
			}
		case n.AgentVersion == nodeTarget:
			row.State = "converged"
			row.Detail = ""
			row.Attempts = 0
			row.CommandID = ""
		case !fleetArchs[n.Arch]:
			row.State = "unsupported"
			row.Detail = "架构 " + n.Arch + " 不在自动更新范围（安卓经 APK 升级）"
		case sums[pkg] == "" && s.terminalPin(nodeTarget, n.Arch, n.BuildFlavor, n.UpgradeFormat) == nil:
			row.State = "unsupported"
			if n.BuildFlavor == FlavorAudio {
				row.Detail = "服务端分发缺少音频包 " + pkg + "，请导入对应版本的音频终端包"
			} else {
				row.Detail = "服务端 /dl/ 缺少 " + pkg + "，请先自升级或补齐分发包"
			}
		case sums[pkg] == "":
			// The release feed names this package, so the gap is one download away.
			row.State = "pending"
			row.Detail = "等待服务端从更新源拉取 " + pkg
		case n.Playing && n.PlayProtect:
			row.State = "waiting_idle"
			row.Detail = "FR-3.10：播放中，空闲后自动升级"
		default:
			s.reconcileCommand(&row, now)
			// Suspend only after failures settle: an in-flight command must get
			// its chance to finish even when the attempt counter hit the cap.
			if row.State == "pending" && row.Attempts >= policy.MaxAttempts {
				row.State = "suspended"
				row.Detail = fmt.Sprintf("连续 %d 次失败已挂起，可在控制台重试", row.Attempts)
			}
		}
		rows[n.NodeID] = row
		s.saveRow(row)
		rep.Nodes = append(rep.Nodes, row)
		rep.Counts[row.State]++
	}
	sort.Slice(rep.Nodes, func(i, j int) bool { return rep.Nodes[i].NodeID < rep.Nodes[j].NodeID })

	// Ring maths run over participants (online, authorized, supported arch);
	// converged members stay in the list so a ring only advances once every
	// member of it reports the target version.
	participants := []domain.NodeUpdateState{}
	for _, r := range rep.Nodes {
		if androidIDs[r.NodeID] {
			continue
		}
		if r.State == "offline" || r.State == "unsupported" {
			continue
		}
		participants = append(participants, r)
	}
	ringSize := (len(participants)*policy.RingPercent + 99) / 100
	if ringSize < 1 {
		ringSize = 1
	}
	if ring*ringSize >= len(participants) {
		ring = 0
	}
	lo := ring * ringSize
	hi := lo + ringSize
	if hi > len(participants) {
		hi = len(participants)
	}
	batch := participants[lo:hi]
	allConverged := len(batch) > 0
	inFlight := 0
	for _, r := range rep.Nodes {
		if r.State == "upgrading" {
			inFlight++
		}
	}
	for _, r := range batch {
		if r.State != "converged" {
			allConverged = false
		}
		if dryRun || r.State != "pending" || inFlight >= policy.MaxParallel {
			continue
		}
		if !force && now-r.LastAttempt < backoffSeconds(r.Attempts) {
			continue
		}
		n, err := s.nodes.Get(r.NodeID)
		if err != nil {
			continue
		}
		ver := s.nodeTarget(n)
		pkg := agentPackageName(ver, n.Arch, n.BuildFlavor, n.UpgradeFormat)
		if sums[pkg] == "" {
			// Fill the /dl/ gap from the feed before issuing, so the terminal never
			// gets a command pointing at a file this server cannot serve.
			sum, err := s.ensureDistPackage(ctx, ver, n.Arch, n.BuildFlavor, n.UpgradeFormat)
			if err != nil {
				r.State = "pending"
				r.Detail = "从更新源拉取 " + pkg + " 失败：" + err.Error()
				rows[r.NodeID] = r
				s.saveRow(r)
				continue
			}
			sums[pkg] = sum
		}
		cmd, err := s.cmds.Create(n.NodeID, domain.CommandAgentUpgrade, domain.CommandParams{
			Version: ver, Arch: n.Arch, SHA256: sums[pkg], URL: "/dl/" + pkg,
		})
		if err != nil {
			r.State = "pending"
			r.Detail = err.Error()
			rows[r.NodeID] = r
			s.saveRow(r)
			continue
		}
		r.State = "upgrading"
		r.Attempts++
		r.LastAttempt = now
		r.CommandID = cmd.ID
		r.Detail = "已下发 agent-upgrade，等待终端执行"
		rows[r.NodeID] = r
		s.saveRow(r)
		inFlight++
	}
	if allConverged {
		ring++
	}
	if len(participants) == 0 {
		ring = 0
	}
	s.mu.Lock()
	s.ring = ring
	s.writeKV("update.ring", fmt.Sprintf("%d", ring))
	s.mu.Unlock()
	rep.Ring = ring
	rep.RingSize = ringSize
	// Refresh states mutated during issuance.
	for i := range rep.Nodes {
		rep.Nodes[i] = rows[rep.Nodes[i].NodeID]
	}
	rep.Counts = map[string]int{}
	for _, r := range rep.Nodes {
		rep.Counts[r.State]++
	}
	return rep
}

// reconcileCommand maps the tracked command's outcome onto the row state. A
// successful install only counts as converged once the heartbeat reports the
// target version, so a restart that never comes back is never marked done.
func (s *Service) reconcileCommand(row *domain.NodeUpdateState, now int64) {
	if row.CommandID == "" {
		pending, err := s.cmds.List(row.NodeID, "pending")
		if err == nil {
			for _, c := range pending {
				if c.Type == domain.CommandAgentUpgrade {
					row.CommandID = c.ID
					break
				}
			}
		}
	}
	if row.CommandID == "" {
		row.State = "pending"
		row.Detail = "等待服务端下发升级指令"
		return
	}
	c, err := s.cmds.Get(row.CommandID)
	if err != nil {
		row.State = "pending"
		row.CommandID = ""
		row.Detail = "等待服务端下发升级指令"
		return
	}
	if c.Status != "done" {
		row.State = "upgrading"
		row.Detail = "终端执行中"
		return
	}
	// The command finished: surface the machine-readable upgrade stage the agent
	// reported so the fleet view can classify where it got to (or failed).
	row.Stage = commandStage(c.Data)
	if c.ResultStatus == "ok" {
		row.State = "upgrading"
		row.Detail = "安装完成，等待重启后心跳确认版本"
		return
	}
	row.State = "pending"
	row.CommandID = ""
	row.Detail = tailLog(c.Log)
}

// commandStage lifts the UpgradeData.stage token out of a finished agent-upgrade
// command's JSON result payload. A command that predates the field, or carried no
// structured data, reports an empty stage rather than guessing.
func commandStage(data []byte) string {
	if len(data) == 0 {
		return ""
	}
	var d struct {
		Stage string `json:"stage"`
	}
	if err := json.Unmarshal(data, &d); err != nil {
		return ""
	}
	return d.Stage
}

// publishedAndroidVersion reports the version_name the operator last published for the
// Android stream endpoint, read from the same dist directory that serves the APK manifest. ok
// is false when no manifest (or no usable version) is present, in which case Android
// nodes have nothing to confirm.
func (s *Service) publishedAndroidVersion() (string, bool) {
	if s.opt.DistDir == "" {
		return "", false
	}
	raw, err := os.ReadFile(filepath.Join(s.opt.DistDir, "android-endpoint-update.json"))
	if err != nil {
		return "", false
	}
	var m struct {
		VersionName string `json:"version_name"`
	}
	if err := json.Unmarshal(raw, &m); err != nil || strings.TrimSpace(m.VersionName) == "" {
		return "", false
	}
	return strings.TrimSpace(m.VersionName), true
}

// androidVersionAhead reports whether the published APK version is newer than the one
// the terminal last reported. Versions are dotted numeric (major[.minor[.patch]]); an
// unparseable current version is treated as behind so the update is still offered.
func androidVersionAhead(published, current string) bool {
	p, pok := parseSemver(published)
	c, cok := parseSemver(current)
	if !pok {
		return false
	}
	if !cok {
		return true
	}
	return p > c
}

func parseSemver(v string) (code int64, ok bool) {
	parts := strings.Split(strings.TrimSpace(v), ".")
	if len(parts) == 0 || parts[0] == "" {
		return 0, false
	}
	nums := make([]int64, 3)
	for i, p := range parts {
		if i > 2 {
			break
		}
		n, err := strconv.ParseInt(p, 10, 64)
		if err != nil {
			return 0, false
		}
		nums[i] = n
	}
	return nums[0]*1_000_000 + nums[1]*1_000 + nums[2], true
}

func backoffSeconds(attempts int) int64 {
	if attempts <= 0 {
		return 0
	}
	return int64(60 * attempts)
}

func tailLog(log string) string {
	log = strings.TrimSpace(log)
	if r := []rune(log); len(r) > 240 {
		log = "…" + string(r[len(r)-240:])
	}
	if log == "" {
		return "终端上报失败"
	}
	return log
}

func readDistSums(dir string) map[string]string {
	out := map[string]string{}
	if dir == "" {
		return out
	}
	raw, err := os.ReadFile(filepath.Join(dir, "SHA256SUMS"))
	if err != nil {
		return out
	}
	for _, line := range strings.Split(string(raw), "\n") {
		parts := strings.Fields(strings.TrimSpace(line))
		if len(parts) >= 2 {
			out[strings.TrimPrefix(parts[1], "*")] = parts[0]
		}
	}
	return out
}

func (s *Service) loadRows() map[string]domain.NodeUpdateState {
	out := map[string]domain.NodeUpdateState{}
	rows, err := s.db.Query(`SELECT node_id,target,state,attempts,last_attempt,command_id,detail,stage FROM update_nodes`)
	if err != nil {
		return out
	}
	defer rows.Close()
	for rows.Next() {
		var r domain.NodeUpdateState
		if err := rows.Scan(&r.NodeID, &r.Target, &r.State, &r.Attempts, &r.LastAttempt, &r.CommandID, &r.Detail, &r.Stage); err == nil {
			out[r.NodeID] = r
		}
	}
	return out
}

func (s *Service) saveRow(r domain.NodeUpdateState) {
	_, _ = s.db.Exec(`INSERT INTO update_nodes(node_id,target,state,attempts,last_attempt,command_id,detail,stage)
		VALUES(?,?,?,?,?,?,?,?)
		ON CONFLICT(node_id) DO UPDATE SET target=excluded.target,state=excluded.state,
		attempts=excluded.attempts,last_attempt=excluded.last_attempt,
		command_id=excluded.command_id,detail=excluded.detail,stage=excluded.stage`,
		r.NodeID, r.Target, r.State, r.Attempts, r.LastAttempt, r.CommandID, r.Detail, r.Stage)
}

// RetryNode clears a suspended terminal's failure counter so the next pass
// picks it up again.
func (s *Service) RetryNode(nodeID string) error {
	res, err := s.db.Exec(`UPDATE update_nodes SET attempts=0,state='pending',command_id='',detail='' WHERE node_id=?`, nodeID)
	if err != nil {
		return err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("终端 %s 没有更新记录", nodeID)
	}
	return nil
}
