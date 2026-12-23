// Local execution of the read-only terminal commands on the machine that hosts the
// server.
//
// The terminal drawers queue a command, watch it turn done, then read the stored state.
// The host has no agent to pick a queued command up, so these two verbs are measured by
// the server itself and written through the same Result path an agent's report uses. That
// is why the queue is reused instead of bypassed: the console, the stored rows and the
// audit trail stay one shape for both node kinds.
//
// Only read-only verbs are eligible. A command that would change this system is refused
// with the command line the operator should run instead — the service is not root, and
// even as root it would be replacing the libraries underneath a stream that is playing.
package commands

import (
	"database/sql"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"

	"hifihub/server/internal/catalog"
	"hifihub/server/internal/domain"
)

// ErrHostChangeRefused is the refusal of a mutating command on the server's own machine.
// The message names the alternative because "not allowed" alone would leave the operator
// looking for a permission to grant.
var ErrHostChangeRefused = errors.New("服务端不代执行本机系统变更，请在主机上手动运行对应命令")

// IsHostChangeRefusal reports err as that refusal.
func IsHostChangeRefusal(err error) bool {
	return errors.Is(err, ErrHostChangeRefused)
}

// localReadOnly lists the command types the server answers for its own machine by
// measuring itself. Adding a verb here is adding a probe the server runs on a console
// click, so nothing that writes belongs in the list.
var localReadOnly = map[string]bool{
	domain.CommandNetdiag: true,
	domain.CommandOSCheck: true,
}

// LocalReadOnly reports whether typ is answered in-process for the host node.
func LocalReadOnly(typ string) bool { return localReadOnly[typ] }

// hostChange lists the verbs that would alter this machine. They are refused separately
// from the agent-only verbs because "the server has no agent" is not the reason a package
// upgrade is declined here.
var hostChange = map[string]bool{
	domain.CommandOSUpgrade:  true,
	domain.CommandAptInstall: true,
	domain.CommandAptSource:  true,
}

// HostChange reports whether typ would change the host system.
func HostChange(typ string) bool { return hostChange[typ] }

// QueueLocal records a read-only command for the server's own machine as pending, to be
// finished by this process. It exists beside Create rather than inside it because the
// caller must learn "the server will measure this itself" before the row is written.
func (s *Service) QueueLocal(nodeID, typ string) (domain.Command, error) {
	if !LocalReadOnly(typ) {
		return domain.Command{}, fmt.Errorf("本机不执行该命令类型：%s", typ)
	}
	var one int
	err := s.db.QueryRow(`SELECT 1 FROM nodes WHERE node_id=?`, nodeID).Scan(&one)
	if errors.Is(err, sql.ErrNoRows) {
		return domain.Command{}, catalog.ErrNotFound
	}
	if err != nil {
		return domain.Command{}, err
	}
	c := domain.Command{
		ID:        "cmd-" + uuid.NewString(),
		NodeID:    nodeID,
		Type:      typ,
		Status:    "pending",
		CreatedAt: time.Now().Unix(),
	}
	_, err = s.db.Exec(`INSERT INTO commands(id,node_id,type,params,status,created_at)
		VALUES(?,?,?,?,?,?)`, c.ID, c.NodeID, c.Type, "{}", c.Status, c.CreatedAt)
	return c, err
}
