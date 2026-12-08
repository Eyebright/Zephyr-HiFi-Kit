package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"
)

// savedServer is one remembered connection. The play cookie is a bearer
// credential for playback only (never management), and the server persists only
// its digest, so caching it locally is what lets a remote survive a restart
// without pairing on every launch.
type savedServer struct {
	Base       string `json:"base"`
	Name       string `json:"name,omitempty"`
	NodeID     string `json:"node_id,omitempty"`
	DeviceKey  string `json:"device_key,omitempty"`
	PlayCookie string `json:"play_cookie,omitempty"`
	LastUsed   int64  `json:"last_used,omitempty"`
}

type config struct {
	Version int           `json:"version"`
	Last    string        `json:"last,omitempty"`
	Servers []savedServer `json:"servers,omitempty"`

	path string
}

const configVersion = 1

// configPath puts the file under the OS config directory so the same binary
// behaves in a service account and in an interactive shell.
func configPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv("ZEPHYR_REMOTE_CONFIG")); p != "" {
		return p, nil
	}
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	if dir == "" {
		return "", errors.New("无法定位用户配置目录")
	}
	return filepath.Join(dir, "zephyr-remote", "config.json"), nil
}

func loadConfig() (*config, error) {
	path, err := configPath()
	if err != nil {
		return &config{Version: configVersion, path: path}, err
	}
	cfg := &config{Version: configVersion, path: path}
	raw, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	if len(raw) > 1<<20 {
		return cfg, errors.New("配置文件过大")
	}
	if err := json.Unmarshal(raw, cfg); err != nil {
		return &config{Version: configVersion, path: path}, fmt.Errorf("配置文件 %s 损坏: %w", path, err)
	}
	cfg.path = path
	// A cookie outlives its grant only until the server rejects it; keeping it
	// regardless is harmless because the play tier answers 401 and the tool then
	// falls back to the pairing path.
	return cfg, nil
}

// save writes atomically. 0600 matches the server's own credential files; on
// Windows the mode is advisory, which is why the stored secret is a playback-only
// grant rather than an administrator session.
func (c *config) save() error {
	if c.path == "" {
		return errors.New("没有配置文件路径")
	}
	if err := os.MkdirAll(filepath.Dir(c.path), 0700); err != nil {
		return err
	}
	c.Version = configVersion
	data, err := json.MarshalIndent(c, "", "  ")
	if err != nil {
		return err
	}
	tmp := c.path + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0600)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err == nil {
		err = f.Sync()
	}
	closeErr := f.Close()
	if err != nil || closeErr != nil {
		_ = os.Remove(tmp)
		return errors.Join(err, closeErr)
	}
	return os.Rename(tmp, c.path)
}

func (c *config) find(base string) *savedServer {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	for i := range c.Servers {
		if strings.TrimRight(c.Servers[i].Base, "/") == base {
			return &c.Servers[i]
		}
	}
	return nil
}

// remember upserts the row for a server and makes it the default. An empty
// nodeID or deviceKey means "leave what is saved", not "clear it": most verbs
// only know the address, and dropping a working terminal pick because the user
// ran one command without -node would be worse than keeping it. clearDevice is
// the one place that erases.
func (c *config) remember(base, name, nodeID, deviceKey string) error {
	if base == "" {
		return nil
	}
	if s := c.find(base); s != nil {
		if name != "" {
			s.Name = name
		}
		if nodeID != "" {
			s.NodeID = nodeID
		}
		if deviceKey != "" {
			s.DeviceKey = deviceKey
		}
	} else {
		c.Servers = append(c.Servers, savedServer{Base: base, Name: name, NodeID: nodeID, DeviceKey: deviceKey})
	}
	c.touchRow(base)
	// Two dozen entries is far beyond a home LAN; trimming keeps the file readable
	// if someone points the remote at a lab network.
	if len(c.Servers) > 24 {
		sort.SliceStable(c.Servers, func(i, j int) bool { return c.Servers[i].LastUsed > c.Servers[j].LastUsed })
		c.Servers = c.Servers[:24]
	}
	return c.save()
}

// touchRow records usage in memory only; remember saves right after it calls this.
func (c *config) touchRow(base string) {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if s := c.find(base); s != nil {
		s.LastUsed = time.Now().Unix()
	} else {
		c.Servers = append(c.Servers, savedServer{Base: base, LastUsed: time.Now().Unix()})
	}
	c.Last = base
}

// touch records that an address was used, creating the row if it is new, so a
// plain `-server <ip> status` still opens there next time.
func (c *config) touch(base string) error {
	base = strings.TrimRight(strings.TrimSpace(base), "/")
	if base == "" {
		return nil
	}
	c.touchRow(base)
	return c.save()
}

func (c *config) saveCookie(base, token string) error {
	if base == "" || token == "" {
		return nil
	}
	if s := c.find(base); s != nil {
		s.PlayCookie = token
	} else {
		c.Servers = append(c.Servers, savedServer{Base: base, PlayCookie: token, LastUsed: time.Now().Unix()})
	}
	return c.save()
}

func (c *config) nodeFor(base string) string {
	if s := c.find(base); s != nil {
		return s.NodeID
	}
	return ""
}

// deviceFor returns the remembered output, but only while it still belongs to
// the remembered terminal: a node switch must not silently reuse another
// terminal's device_key. A key with no node part at all is a bare hw name that
// can never be matched, so it is dropped here, in memory, and the save that
// follows converges the row on the canonical <node>::<hw> form.
func (c *config) deviceFor(base, nodeID string) string {
	s := c.find(base)
	if s == nil || s.DeviceKey == "" {
		return ""
	}
	if strings.HasPrefix(s.DeviceKey, nodeID+"::") {
		return s.DeviceKey
	}
	if !strings.Contains(s.DeviceKey, "::") {
		s.DeviceKey = ""
	}
	return ""
}

// clearDevice forgets a remembered output for one terminal, used when the saved
// pick stops resolving so the stale value cannot poison every later call. A
// value that names another terminal, or a legacy bare hw name, is not this
// node's memory and is left alone here; deviceFor already ignores it.
func (c *config) clearDevice(base, nodeID string) error {
	s := c.find(base)
	if s == nil || !strings.HasPrefix(s.DeviceKey, nodeID+"::") {
		return nil
	}
	s.DeviceKey = ""
	return c.save()
}

func (c *config) cookieFor(base string) string {
	if s := c.find(base); s != nil {
		return s.PlayCookie
	}
	return ""
}

func (c *config) nameFor(arg string) (string, bool) {
	arg = strings.ToLower(strings.TrimSpace(arg))
	if arg == "" {
		return "", false
	}
	for _, s := range c.Servers {
		if strings.Contains(strings.ToLower(s.Name), arg) || strings.Contains(strings.ToLower(s.Base), arg) {
			return s.Base, true
		}
	}
	return "", false
}

func (c *config) clearServers() error {
	c.Servers = nil
	c.Last = ""
	return c.save()
}

// resolveClient decides which server a run talks to. The order is: an explicit
// address, a named saved server, the last used server, then a fresh discovery.
// Falling back to discovery on a stale saved address is what keeps the tool usable
// after the server's DHCP lease moves.
func resolveClient(ctx context.Context, o runOpts, cfg *config) (*client, error) {
	addr := strings.TrimSpace(o.server)
	if addr == "" && o.verb == "connect" && len(o.args) > 0 {
		arg := strings.Join(o.args, " ")
		if base, ok := cfg.nameFor(arg); ok {
			addr = base
		} else {
			addr = arg
		}
	}
	if addr == "" {
		addr = cfg.Last
	}
	if addr == "" {
		found, err := discover(ctx, o.dopts())
		if err != nil {
			fmt.Fprintln(os.Stderr, "zephyr-remote: 发现提示:", err)
		}
		if len(found) == 0 {
			return nil, errors.New("没有发现服务器, 请用 -server <ip> 指定, 或先运行 zephyr-remote discover")
		}
		addr = found[0].base
	}
	c, err := newClient(addr)
	if err != nil {
		return nil, err
	}
	c.cfg = cfg
	c.noSave = o.noSave
	if ck := cfg.cookieFor(c.base); ck != "" {
		c.setPlayCookie(ck)
	}
	if err := c.probe(ctx); err != nil {
		// A saved address that stopped answering is worth one discovery retry
		// before it becomes the user's problem.
		if strings.TrimSpace(o.server) == "" {
			if found, derr := discover(ctx, o.dopts()); derr == nil && len(found) > 0 {
				if c2, cerr := newClient(found[0].base); cerr == nil {
					c2.cfg = cfg
					c2.noSave = o.noSave
					if perr := c2.probe(ctx); perr == nil {
						return c2, nil
					}
				}
			}
		}
		return nil, fmt.Errorf("连接 %s 失败: %w", c.base, err)
	}
	return c, nil
}
