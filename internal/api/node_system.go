// One read of a machine's system facts: what the console's 系统信息 card renders.
//
// The host answers it live, because the machine running the server has no agent to
// ask — the same reason `power` below answers from the in-process endpoint instead
// of a queued command. A terminal answers from its last heartbeat, which carries
// the whole-machine CPU, memory and temperature the agent read about itself. The
// `source` field is the difference made visible rather than hidden: a heartbeat
// number is real but not current, and a card that presented it as live would say
// something the server cannot support.
package api

import (
	"log/slog"
	"net/http"

	"hifihub/server/internal/domain"
	"hifihub/server/internal/hostapt"
	"hifihub/server/internal/hostinfo"
	"hifihub/server/internal/metrics"
)

// nodeSystem answers GET /api/v1/nodes/{id}/system.
func (a *API) nodeSystem(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	n, err := a.nodes.Get(id)
	if err != nil {
		writeServiceError(w, http.StatusNotFound, err)
		return
	}
	view := systemFromNode(n)
	if n.Local {
		view = a.hostSystem(n, view)
	}
	view.Packages = a.packageSummary(id, n.Local)
	writeJSON(w, http.StatusOK, view)
}

// systemView is the console contract. Zero values mean "this machine cannot say",
// which the renderer turns into 未检测到; the fields are never invented from a
// neighbouring value to make a row look complete.
type systemView struct {
	NodeID         string          `json:"node_id"`
	Source         string          `json:"source"` // live|heartbeat
	CollectedAt    int64           `json:"collected_at"`
	Hostname       string          `json:"hostname,omitempty"`
	Arch           string          `json:"arch,omitempty"`
	Distro         string          `json:"distro,omitempty"`
	DistroID       string          `json:"distro_id,omitempty"`
	DistroVersion  string          `json:"distro_version,omitempty"`
	DistroCodename string          `json:"distro_codename,omitempty"`
	Kernel         string          `json:"kernel,omitempty"`
	Cores          int             `json:"cores"`
	CPUPercent     float64         `json:"cpu_percent"`
	MemTotalMB     float64         `json:"mem_total_mb"`
	MemUsedMB      float64         `json:"mem_used_mb"`
	MemPercent     float64         `json:"mem_percent"`
	Load           [3]float64      `json:"load"`
	UptimeSec      float64         `json:"uptime_sec"`
	TempC          float64         `json:"temp_c"`
	Process        systemProcess   `json:"process"`
	Disks          []metrics.Disk  `json:"disks"`
	Packages       *systemPackages `json:"packages,omitempty"`
	ServerVersion  string          `json:"server_version,omitempty"`
	AgentVersion   string          `json:"agent_version,omitempty"`
}

// systemProcess is the server (or agent) process's own share, kept separate from
// the machine numbers for the same reason an agent reports both.
type systemProcess struct {
	CPUPercent float64 `json:"cpu_percent"`
	MemMB      float64 `json:"mem_mb"`
}

// systemPackages is the maintenance summary the host drawer's 软件包体检 renders. It is
// read from the stored state, never measured inline: this endpoint is polled, and a
// package list is produced by a command the operator starts on purpose.
//
// UpgradeCommand is text for the operator to copy, present only for the machine running
// this process. The server does not run it: the service is unprivileged, and the upgrade
// would replace the libraries underneath whatever is playing.
type systemPackages struct {
	CheckedAt      int64  `json:"checked_at,omitempty"`
	Upgradable     int    `json:"upgradable"`
	RebootRequired bool   `json:"reboot_required"`
	UpgradeCommand string `json:"upgrade_command,omitempty"`
}

// packageSummary reads what the last os-check left behind. No check yet means the block
// reports that honestly rather than showing zero, which would read as "up to date".
func (a *API) packageSummary(id string, local bool) *systemPackages {
	if a.cmds == nil {
		return nil
	}
	st, err := a.cmds.OSUpdates(id)
	if err != nil {
		slog.Warn("package state read failed", "node_id", id, "err", err)
		return nil
	}
	pkg := &systemPackages{
		CheckedAt:      st.LastCheck,
		Upgradable:     len(st.Packages),
		RebootRequired: st.RebootRequired,
	}
	if local {
		pkg.UpgradeCommand = hostapt.UpgradeCommand
	}
	return pkg
}

func systemFromNode(n domain.Node) systemView {
	return systemView{
		NodeID:       n.NodeID,
		Source:       "heartbeat",
		CollectedAt:  n.LastSeen,
		Arch:         n.Arch,
		Distro:       n.Distro,
		Kernel:       n.Kernel,
		CPUPercent:   n.CPU,
		MemUsedMB:    n.MemMB,
		TempC:        n.TempC,
		AgentVersion: n.AgentVersion,
		Process:      systemProcess{CPUPercent: n.AgentCPU, MemMB: n.AgentMemMB},
		Disks:        []metrics.Disk{},
	}
}

// hostSystem fills the live shape for the machine running this process. Disks come
// from the same reader as /metrics/server (data directory first, then every music
// mount), so the two surfaces cannot disagree about how full a volume is.
//
// Nothing here is exposed below the administrator tier: a hostname, a kernel
// string and a volume layout are a fingerprint, and GET /metrics/server is public
// by design. The play-scope node view keeps its own field whitelist for the same
// reason.
func (a *API) hostSystem(n domain.Node, view systemView) systemView {
	stats := hostinfo.Sample()
	cpu, mem := metrics.ProcessStats()
	view.Source = "live"
	view.CollectedAt = stats.CollectedAt
	view.Hostname = stats.Hostname
	view.Arch = stats.Arch
	view.Cores = stats.Cores
	view.CPUPercent = stats.CPUPercent
	view.MemTotalMB = stats.MemTotalMB
	view.MemUsedMB = stats.MemUsedMB
	view.MemPercent = stats.MemPercent
	view.Load = stats.Load
	view.UptimeSec = stats.UptimeSec
	view.TempC = stats.TempC
	view.Kernel = n.Kernel
	view.Distro = n.Distro
	view.DistroID = stats.DistroID
	view.DistroVersion = stats.DistroVersion
	view.DistroCodename = stats.DistroCodename
	view.ServerVersion = metrics.Version
	view.AgentVersion = metrics.Version
	view.Process = systemProcess{CPUPercent: cpu, MemMB: mem}
	view.Disks = metrics.Disks(a.diskTargets())
	return view
}
