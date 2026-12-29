package mcp

import (
	"encoding/json"
	"fmt"
	"net/url"
)

// SupportedProtocolVersions are the MCP revisions this server negotiates. A
// client that asks for one of them gets it echoed back (strict clients abort on
// a mismatched echo); anything else gets -32022 with the supported list, which
// is how the 2026-07-28 line expects a modern client to renegotiate.
var SupportedProtocolVersions = []string{"2025-03-26", "2025-06-18", "2025-11-25"}

// ProtocolVersion is the default advertised when a client names nothing.
const ProtocolVersion = "2025-06-18"

func negotiateVersion(requested string) (string, bool) {
	if requested == "" {
		return ProtocolVersion, true
	}
	for _, v := range SupportedProtocolVersions {
		if v == requested {
			return v, true
		}
	}
	return "", false
}

type Tool struct {
	Name   string
	Desc   string
	Schema map[string]any
	// Write marks tools that change playback or device state. A read-only agent
	// token sees only the non-write tools in tools/list, and tools/call refuses
	// the rest — the tier is enforced server-side, not by client etiquette.
	Write bool
	Call  func(a map[string]any) (method, path string, q url.Values, body any)
}

func str(a map[string]any, k string) string {
	s, _ := a[k].(string)
	return s
}

func num(a map[string]any, k string) float64 {
	n, _ := a[k].(float64)
	return n
}

func nodePath(a map[string]any, suffix string) string {
	return "/api/v1/nodes/" + url.PathEscape(str(a, "node_id")) + suffix
}

func devQuery(a map[string]any) url.Values {
	q := url.Values{}
	if dk := str(a, "device_key"); dk != "" {
		q.Set("device_key", dk)
	}
	return q
}

func obj(props map[string]any, required ...string) map[string]any {
	return map[string]any{"type": "object", "properties": props, "required": required}
}

func sProp(desc string) map[string]any { return map[string]any{"type": "string", "description": desc} }
func nProp(desc string) map[string]any { return map[string]any{"type": "number", "description": desc} }

const DeviceKeyDoc = "播放设备键，格式 <node_id>::<hw>（如 n-xxx::hw:3,0）；省略时用终端当前活动设备"

var Tools = []Tool{
	{"list_nodes", "列出所有终端节点（node_id、别名、在线状态、agent 版本）", obj(map[string]any{}), false,
		func(a map[string]any) (string, string, url.Values, any) {
			return "GET", "/api/v1/nodes", nil, nil
		}},
	{"list_playback_devices", "列出当前可播放的激活设备及其播放状态", obj(map[string]any{}), false,
		func(a map[string]any) (string, string, url.Values, any) {
			return "GET", "/api/v1/playback/devices", nil, nil
		}},
	{"list_devices", "列出某终端上报的 ALSA 播放设备（hw 标识、名称、启用态）", obj(map[string]any{"node_id": sProp("终端 node_id")}, "node_id"), false,
		func(a map[string]any) (string, string, url.Values, any) {
			return "GET", nodePath(a, "/devices"), nil, nil
		}},
	{"player_status", "查询播放状态：曲目、位置 pts、缓冲、音量、设备、暂停态", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), false,
		func(a map[string]any) (string, string, url.Values, any) {
			return "GET", nodePath(a, "/play"), devQuery(a), nil
		}},
	{"play_track", "推送曲目到终端立即播放（替换队列为该曲）", obj(map[string]any{"node_id": sProp("终端 node_id"), "track_id": sProp("曲库 track id"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "track_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/play"), nil, map[string]any{"track_id": str(a, "track_id"), "device_key": str(a, "device_key")}
		}},
	{"pause", "暂停播放", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/pause"), devQuery(a), map[string]any{}
		}},
	{"resume", "恢复播放", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/resume"), devQuery(a), map[string]any{}
		}},
	{"stop", "停止播放并清空终端缓冲", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/stop"), devQuery(a), map[string]any{}
		}},
	{"seek", "跳转到指定毫秒位置", obj(map[string]any{"node_id": sProp("终端 node_id"), "position_ms": nProp("目标位置（毫秒）"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "position_ms"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/seek"), nil, map[string]any{"position_ms": int(num(a, "position_ms")), "device_key": str(a, "device_key")}
		}},
	{"set_volume", "设置音量 0-100（位完美直通时增益由设备策略承载：硬件音量或钉 100，值留待软件播放）", obj(map[string]any{"node_id": sProp("终端 node_id"), "volume": nProp("0-100"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "volume"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/volume"), nil, map[string]any{"volume": int(num(a, "volume")), "device_key": str(a, "device_key")}
		}},
	{"select_device", "切换终端的播放设备（hw 标识，需已激活）", obj(map[string]any{"node_id": sProp("终端 node_id"), "device": sProp("ALSA hw 标识，如 hw:3,0"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "device"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/device"), nil, map[string]any{"device": str(a, "device"), "device_key": str(a, "device_key")}
		}},
	{"queue_get", "查询设备播放队列与当前位置", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), false,
		func(a map[string]any) (string, string, url.Values, any) {
			return "GET", nodePath(a, "/queue"), devQuery(a), nil
		}},
	{"queue_set", "整队替换；play_if_idle=true 时空闲立即开播", obj(map[string]any{"node_id": sProp("终端 node_id"), "track_ids": map[string]any{"type": "array", "items": map[string]any{"type": "string"}, "description": "曲目 id 列表"}, "position": nProp("起播索引"), "play_if_idle": map[string]any{"type": "boolean"}, "device_key": sProp(DeviceKeyDoc)}, "node_id", "track_ids"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "PUT", nodePath(a, "/queue"), nil, a
		}},
	{"queue_enqueue", "追加单曲到队尾", obj(map[string]any{"node_id": sProp("终端 node_id"), "track_id": sProp("曲目 id"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "track_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/queue/enqueue"), nil, map[string]any{"track_id": str(a, "track_id"), "device_key": str(a, "device_key")}
		}},
	{"queue_next", "下一首", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/queue/next"), devQuery(a), map[string]any{}
		}},
	{"queue_prev", "上一首", obj(map[string]any{"node_id": sProp("终端 node_id"), "device_key": sProp(DeviceKeyDoc)}, "node_id"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/queue/prev"), devQuery(a), map[string]any{}
		}},
	{"queue_jump", "跳到队列中指定索引", obj(map[string]any{"node_id": sProp("终端 node_id"), "index": nProp("队列索引"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "index"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/queue/jump"), devQuery(a), map[string]any{"index": int(num(a, "index"))}
		}},
	{"queue_mode", "设置播放模式 sequence/loop_all/loop_one/shuffle", obj(map[string]any{"node_id": sProp("终端 node_id"), "mode": sProp("sequence|loop_all|loop_one|shuffle"), "device_key": sProp(DeviceKeyDoc)}, "node_id", "mode"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "POST", nodePath(a, "/queue/mode"), nil, map[string]any{"mode": str(a, "mode"), "device_key": str(a, "device_key")}
		}},
	{"search_library", "检索曲库：category=albums/tracks/artists/genres/years，q 关键词，返回带 track id 的分页结果", obj(map[string]any{"q": sProp("关键词"), "category": sProp("albums|tracks|artists|genres|years|composers|folders"), "page": nProp("页码，从 1 起"), "page_size": nProp("每页条数"), "artist": sProp("艺术家过滤"), "album": sProp("专辑过滤")}), false,
		func(a map[string]any) (string, string, url.Values, any) {
			q := url.Values{}
			for _, k := range []string{"q", "category", "artist", "album"} {
				if v := str(a, k); v != "" {
					q.Set(k, v)
				}
			}
			for _, k := range []string{"page", "page_size"} {
				if v := num(a, k); v > 0 {
					q.Set(k, fmt.Sprintf("%d", int(v)))
				}
			}
			return "GET", "/api/v1/library/browse", q, nil
		}},
	{"eq_get", "读取设备 EQ/DSP 配置（16 段图形或 PEQ、前置增益、启用态）", obj(map[string]any{"node_id": sProp("终端 node_id"), "hw": sProp("ALSA hw 标识，如 hw:3,0")}, "node_id", "hw"), false,
		func(a map[string]any) (string, string, url.Values, any) {
			return "GET", nodePath(a, "/devices/"+url.PathEscape(str(a, "hw"))+"/dsp"), nil, nil
		}},
	{"eq_set", "写入设备 EQ/DSP 配置；config 为完整配置对象（enabled/preset/preamp/bands/mode/peq）", obj(map[string]any{"node_id": sProp("终端 node_id"), "hw": sProp("ALSA hw 标识"), "config": map[string]any{"type": "object", "description": "EQ 配置对象"}}, "node_id", "hw", "config"), true,
		func(a map[string]any) (string, string, url.Values, any) {
			return "PUT", nodePath(a, "/devices/"+url.PathEscape(str(a, "hw"))+"/dsp"), nil, a["config"]
		}},
}

// ToolDefs renders the tools/list payload, keeping only the tiers the scope
// allows. readOnly drops every Write tool instead of hiding it behind an error.
func ToolDefs(readOnly bool) []any {
	out := make([]any, 0, len(Tools))
	for _, t := range Tools {
		if readOnly && t.Write {
			continue
		}
		out = append(out, map[string]any{"name": t.Name, "description": t.Desc, "inputSchema": t.Schema})
	}
	return out
}

func toolText(text string, isErr bool) any {
	return map[string]any{
		"content": []any{map[string]any{"type": "text", "text": text}},
		"isError": isErr,
	}
}

type RpcErr struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

// Caller executes one admin-API request on behalf of a tool. The stdio plugin
// implements it over HTTP with a session cookie; the in-process endpoint
// implements it against the same handlers with the internal token.
type Caller interface {
	Do(method, path string, q url.Values, body any) (int, []byte, error)
}

// Dispatch answers a single JSON-RPC request. serverName/serverVersion feed the
// initialize handshake so both transports advertise themselves honestly.
func Dispatch(c Caller, serverName, serverVersion string, method string, params json.RawMessage, readOnly bool) (any, *RpcErr) {
	switch method {
	case "initialize":
		var p struct {
			ProtocolVersion string `json:"protocolVersion"`
		}
		_ = json.Unmarshal(params, &p)
		agreed, ok := negotiateVersion(p.ProtocolVersion)
		if !ok {
			return nil, &RpcErr{Code: -32022, Message: "unsupported protocol version", Data: map[string]any{
				"supported": SupportedProtocolVersions, "requested": p.ProtocolVersion,
			}}
		}
		return map[string]any{
			"protocolVersion": agreed,
			"capabilities":    map[string]any{"tools": map[string]any{}},
			"serverInfo":      map[string]any{"name": serverName, "version": serverVersion},
			"instructions":    "用 search_library 找曲目，list_playback_devices 选设备，play_track/pause/queue_* 控制播放；node_id 来自 list_nodes。",
		}, nil
	case "ping":
		return map[string]any{}, nil
	case "tools/list":
		return map[string]any{"tools": ToolDefs(readOnly)}, nil
	case "tools/call":
		var p struct {
			Name      string         `json:"name"`
			Arguments map[string]any `json:"arguments"`
		}
		if err := json.Unmarshal(params, &p); err != nil {
			return nil, &RpcErr{Code: -32602, Message: "invalid params"}
		}
		for _, t := range Tools {
			if t.Name != p.Name {
				continue
			}
			if readOnly && t.Write {
				return toolText(`{"error":"token is read-only; this tool needs the playback-control tier"}`, true), nil
			}
			if p.Arguments == nil {
				p.Arguments = map[string]any{}
			}
			m, path, q, body := t.Call(p.Arguments)
			status, data, err := c.Do(m, path, q, body)
			if err != nil {
				return toolText(`{"error":`+jsonString(err.Error())+`}`, true), nil
			}
			return toolText(string(data), status >= 400), nil
		}
		return nil, &RpcErr{Code: -32602, Message: "unknown tool: " + p.Name}
	}
	return nil, &RpcErr{Code: -32601, Message: "method not found: " + method}
}

func jsonString(s string) string {
	b, err := json.Marshal(s)
	if err != nil {
		return `"error"`
	}
	return string(b)
}

type rpcReq struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id,omitempty"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params,omitempty"`
}

// HandleMessage answers one JSON-RPC frame (single object or batch array) and
// renders the response exactly as the transport should write it. Notifications
// (no id) yield nil so the caller can answer 202 with an empty body.
func HandleMessage(c Caller, serverName, serverVersion string, body []byte, readOnly bool) ([]byte, error) {
	body = trimSpace(body)
	if len(body) == 0 {
		return nil, nil
	}
	if body[0] == '[' {
		var batch []rpcReq
		if err := json.Unmarshal(body, &batch); err != nil {
			return rpcErrorRaw(nil, -32700, "parse error"), nil
		}
		out := []json.RawMessage{}
		for _, req := range batch {
			if b, err := handleOne(c, serverName, serverVersion, req, readOnly); err == nil && b != nil {
				out = append(out, b)
			}
		}
		if len(out) == 0 {
			return nil, nil
		}
		return json.Marshal(out)
	}
	var req rpcReq
	if err := json.Unmarshal(body, &req); err != nil {
		return rpcErrorRaw(nil, -32700, "parse error"), nil
	}
	return handleOne(c, serverName, serverVersion, req, readOnly)
}

func handleOne(c Caller, serverName, serverVersion string, req rpcReq, readOnly bool) (json.RawMessage, error) {
	if req.ID == nil {
		return nil, nil // notification
	}
	result, rerr := Dispatch(c, serverName, serverVersion, req.Method, req.Params, readOnly)
	resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
	if rerr != nil {
		resp["error"] = rerr
	} else {
		resp["result"] = result
	}
	return json.Marshal(resp)
}

func rpcErrorRaw(id any, code int, msg string) []byte {
	b, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": id, "error": &RpcErr{Code: code, Message: msg}})
	return b
}

func trimSpace(b []byte) []byte {
	for len(b) > 0 && (b[0] == ' ' || b[0] == '\t' || b[0] == '\n' || b[0] == '\r') {
		b = b[1:]
	}
	for len(b) > 0 && (b[len(b)-1] == ' ' || b[len(b)-1] == '\t' || b[len(b)-1] == '\n' || b[len(b)-1] == '\r') {
		b = b[:len(b)-1]
	}
	return b
}
