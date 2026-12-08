package mcp

import "encoding/json"

// 协议版本。
//
// 2026-07-28 是当前现代版本（无握手、每请求携带 _meta）；
// 2025 系列仍被大量 Agent 客户端使用，因此同时支持旧版 initialize 语义。
const (
	ProtocolModern       = "2026-07-28"
	ProtocolLegacyLatest = "2025-11-25"
)

var supportedLegacy = map[string]bool{
	"2025-11-25": true,
	"2025-06-18": true,
	"2025-03-26": true,
}

// JSON-RPC 错误码（含 MCP 2026-07-28 规定的服务端保留码）。
const (
	codeParse          = -32700
	codeInvalidRequest = -32600
	codeMethodNotFound = -32601
	codeInvalidParams  = -32602
	codeInternal       = -32603
	codeHeaderMismatch = -32020
	codeUnsupportedVer = -32022
)

type rpcRequest struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Method  string          `json:"method"`
	Params  json.RawMessage `json:"params"`
}

func (r rpcRequest) isNotification() bool {
	return len(r.ID) == 0 || string(r.ID) == "null"
}

func (r rpcRequest) responseID() json.RawMessage {
	if len(r.ID) == 0 {
		return json.RawMessage("null")
	}
	return r.ID
}

type rpcResponse struct {
	JSONRPC string          `json:"jsonrpc"`
	ID      json.RawMessage `json:"id"`
	Result  any             `json:"result,omitempty"`
	Error   *rpcError       `json:"error,omitempty"`
}

type rpcError struct {
	Code    int    `json:"code"`
	Message string `json:"message"`
	Data    any    `json:"data,omitempty"`
}

func (e *rpcError) Error() string { return e.Message }

// serverInfo 是 MCP 的服务器标识。
type serverInfo struct {
	Name    string `json:"name"`
	Version string `json:"version"`
}

type metaEnvelope struct {
	Meta map[string]json.RawMessage `json:"_meta"`
}

func paramsMetaVersion(params json.RawMessage) string {
	if len(params) == 0 {
		return ""
	}
	var env metaEnvelope
	if err := json.Unmarshal(params, &env); err != nil {
		return ""
	}
	raw, ok := env.Meta["io.modelcontextprotocol/protocolVersion"]
	if !ok {
		return ""
	}
	var v string
	_ = json.Unmarshal(raw, &v)
	return v
}
