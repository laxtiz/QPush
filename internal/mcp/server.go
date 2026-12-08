package mcp

import (
	"bytes"
	"context"
	"crypto/subtle"
	"encoding/base64"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"strings"
	"time"

	"qpush/internal/ingest"
	"qpush/internal/store"
)

// maxBody 是 MCP JSON-RPC 请求体上限（含 Markdown/卡片与参数开销）。
const maxBody = 256 << 10

// toolCallTimeout 覆盖单次工具调用（send_message 的 wait_seconds 最长 20 秒）。
const toolCallTimeout = 30 * time.Second

type era int

const (
	eraLegacy era = iota
	eraModern
)

type scope int

const (
	scopeAdmin scope = iota
	scopeToken
)

// Options 是 MCP 服务的可选项。
type Options struct {
	// AdminToken 为空表示关闭管理型 MCP（/mcp 返回 503）。
	AdminToken string
	// AllowedOrigins 是额外允许的浏览器 Origin（同源始终允许）。
	AllowedOrigins []string
	// BaseURL 用于在 create_token 结果里拼出推送地址。
	BaseURL string
	// Version 是 serverInfo.version。
	Version string
}

// Server 同时承载 POST /mcp 与 POST /h/{token}/mcp。
type Server struct {
	store      *store.Store
	ingest     *ingest.Ingest
	log        *slog.Logger
	adminToken string
	origins    map[string]bool
	baseURL    string
	version    string
	adminOn    bool
}

// New 创建 MCP 服务。
func New(st *store.Store, in *ingest.Ingest, log *slog.Logger, opts Options) *Server {
	origins := make(map[string]bool, len(opts.AllowedOrigins))
	for _, o := range opts.AllowedOrigins {
		o = strings.TrimSpace(o)
		if o != "" {
			origins[o] = true
		}
	}
	version := strings.TrimSpace(opts.Version)
	if version == "" {
		version = "dev"
	}
	return &Server{
		store:      st,
		ingest:     in,
		log:        log,
		adminToken: opts.AdminToken,
		origins:    origins,
		baseURL:    strings.TrimRight(opts.BaseURL, "/"),
		version:    version,
		adminOn:    opts.AdminToken != "",
	}
}

// AdminEnabled 表示 /mcp 是否启用。
func (s *Server) AdminEnabled() bool { return s.adminOn }

// Register 注册 MCP 路由。
//
// Go 1.22+ 的 ServeMux 会优先匹配字面量 "mcp"，因此
// /h/{token}/mcp 不会被 /h/{token}/{format} 抢走。
func (s *Server) Register(mux *http.ServeMux) {
	mux.HandleFunc("POST /mcp", s.handleAdmin)
	mux.HandleFunc("POST /h/{token}/mcp", s.handleToken)
	mux.HandleFunc("OPTIONS /mcp", s.handleOptions)
	mux.HandleFunc("OPTIONS /h/{token}/mcp", s.handleOptions)
	mux.HandleFunc("GET /mcp", methodNotAllowed)
	mux.HandleFunc("DELETE /mcp", methodNotAllowed)
	mux.HandleFunc("GET /h/{token}/mcp", methodNotAllowed)
	mux.HandleFunc("DELETE /h/{token}/mcp", methodNotAllowed)
}

// handleOptions 处理浏览器型 MCP 客户端的 CORS 预检。
func (s *Server) handleOptions(w http.ResponseWriter, r *http.Request) {
	if !s.applyCORS(w, r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "origin_not_allowed"})
		return
	}
	w.Header().Set("Access-Control-Allow-Methods", "POST, OPTIONS")
	w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, MCP-Protocol-Version, Mcp-Method, Mcp-Name")
	w.Header().Set("Access-Control-Max-Age", "600")
	w.WriteHeader(http.StatusNoContent)
}

// applyCORS 校验 Origin，并在允许时为响应加上 CORS 头。返回 false 表示应拒绝。
func (s *Server) applyCORS(w http.ResponseWriter, r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if !s.originAllowed(r) {
		return false
	}
	w.Header().Set("Access-Control-Allow-Origin", origin)
	w.Header().Add("Vary", "Origin")
	return true
}

func methodNotAllowed(w http.ResponseWriter, _ *http.Request) {
	w.Header().Set("Allow", "POST")
	writeJSON(w, http.StatusMethodNotAllowed, map[string]any{
		"ok":    false,
		"error": "method_not_allowed",
		"hint":  "MCP 使用 Streamable HTTP：仅支持 POST；不提供 SSE（GET）流",
	})
}

func (s *Server) handleAdmin(w http.ResponseWriter, r *http.Request) {
	if !s.applyCORS(w, r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "origin_not_allowed"})
		return
	}
	if !s.adminOn {
		writeJSON(w, http.StatusServiceUnavailable, map[string]any{
			"ok":    false,
			"error": "mcp_admin_disabled",
			"hint":  "设置 MCP_TOKEN 后重启即可启用管理型 MCP",
		})
		return
	}
	if !s.authorized(r) {
		w.Header().Set("WWW-Authenticate", `Bearer realm="qpush"`)
		writeJSON(w, http.StatusUnauthorized, map[string]any{
			"ok":    false,
			"error": "unauthorized",
			"hint":  "使用 Authorization: Bearer <MCP_TOKEN>",
		})
		return
	}
	s.handle(w, r, scopeAdmin, nil, nil)
}

func (s *Server) handleToken(w http.ResponseWriter, r *http.Request) {
	if !s.applyCORS(w, r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "origin_not_allowed"})
		return
	}
	tok, target, err := s.store.LookupToken(r.Context(), r.PathValue("token"))
	if err != nil {
		writeJSON(w, http.StatusNotFound, map[string]any{"ok": false, "error": "invalid_token"})
		return
	}
	s.handle(w, r, scopeToken, tok, target)
}

func (s *Server) authorized(r *http.Request) bool {
	const prefix = "Bearer "
	h := r.Header.Get("Authorization")
	if len(h) <= len(prefix) || !strings.EqualFold(h[:len(prefix)], prefix) {
		return false
	}
	got := strings.TrimSpace(h[len(prefix):])
	return subtle.ConstantTimeCompare([]byte(got), []byte(s.adminToken)) == 1
}

func (s *Server) originAllowed(r *http.Request) bool {
	origin := r.Header.Get("Origin")
	if origin == "" {
		return true
	}
	if s.origins[origin] {
		return true
	}
	u, err := url.Parse(origin)
	if err != nil || u.Host == "" {
		return false
	}
	return strings.EqualFold(u.Host, r.Host)
}

func (s *Server) handle(w http.ResponseWriter, r *http.Request, sc scope, tok *store.PushToken, target *store.Target) {
	if !s.originAllowed(r) {
		writeJSON(w, http.StatusForbidden, map[string]any{"ok": false, "error": "origin_not_allowed"})
		return
	}

	r.Body = http.MaxBytesReader(w, r.Body, maxBody+1)
	body, err := io.ReadAll(r.Body)
	if err != nil {
		writeJSON(w, http.StatusRequestEntityTooLarge, map[string]any{"ok": false, "error": "body_too_large"})
		return
	}
	trimmed := bytes.TrimSpace(body)
	if len(trimmed) == 0 {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: codeParse, Message: "请求体为空"},
		})
		return
	}

	ctx, cancel := context.WithTimeout(r.Context(), toolCallTimeout)
	defer cancel()

	if trimmed[0] == '[' {
		s.handleBatch(ctx, w, r, sc, tok, target, trimmed)
		return
	}

	resp, status, notification := s.processOne(ctx, r, sc, tok, target, trimmed)
	if notification {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, status, resp)
}

func (s *Server) handleBatch(ctx context.Context, w http.ResponseWriter, r *http.Request, sc scope, tok *store.PushToken, target *store.Target, body []byte) {
	var items []json.RawMessage
	if err := json.Unmarshal(body, &items); err != nil {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: codeParse, Message: "批量请求不是合法 JSON 数组"},
		})
		return
	}
	if len(items) == 0 {
		writeJSON(w, http.StatusBadRequest, rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: codeInvalidRequest, Message: "批量请求为空"},
		})
		return
	}

	out := make([]rpcResponse, 0, len(items))
	for _, item := range items {
		resp, _, notification := s.processOne(ctx, r, sc, tok, target, item)
		if notification {
			continue
		}
		out = append(out, resp)
	}
	if len(out) == 0 {
		w.WriteHeader(http.StatusAccepted)
		return
	}
	writeJSON(w, http.StatusOK, out)
}

// processOne 处理一条 JSON-RPC 消息；notification=true 表示无需响应体。
func (s *Server) processOne(ctx context.Context, r *http.Request, sc scope, tok *store.PushToken, target *store.Target, raw []byte) (rpcResponse, int, bool) {
	var req rpcRequest
	if err := json.Unmarshal(raw, &req); err != nil {
		return rpcResponse{
			JSONRPC: "2.0",
			ID:      json.RawMessage("null"),
			Error:   &rpcError{Code: codeParse, Message: "JSON 解析失败: " + err.Error()},
		}, http.StatusBadRequest, false
	}
	if req.Method == "" {
		return errResponse(req, &rpcError{Code: codeInvalidRequest, Message: "缺少 method"}), http.StatusBadRequest, false
	}
	if req.JSONRPC != "" && req.JSONRPC != "2.0" {
		return errResponse(req, &rpcError{Code: codeInvalidRequest, Message: "仅支持 JSON-RPC 2.0"}), http.StatusBadRequest, false
	}

	er, rerr := s.negotiate(r, req)
	if rerr != nil {
		return errResponse(req, rerr), http.StatusBadRequest, false
	}

	if req.isNotification() {
		// 通知（含 legacy notifications/initialized）只确认接收，不执行任何工具。
		return rpcResponse{}, http.StatusAccepted, true
	}

	result, rerr := s.dispatch(ctx, er, sc, tok, target, req)
	if rerr != nil {
		status := http.StatusOK
		if er == eraModern && rerr.Code == codeMethodNotFound {
			// 2026-07-28：未知方法必须返回 404。
			status = http.StatusNotFound
		}
		return errResponse(req, rerr), status, false
	}
	if result == nil {
		// 保证成功响应始终带 result（例如客户端给通知类方法带了 id）。
		result = map[string]any{}
	}
	if er == eraModern {
		result = markComplete(result)
	}
	return rpcResponse{JSONRPC: "2.0", ID: req.responseID(), Result: result}, http.StatusOK, false
}

// markComplete 为现代版本的 map 结果补上 resultType（2026-07-28 要求所有结果携带）。
func markComplete(v any) any {
	if m, ok := v.(map[string]any); ok {
		if _, exists := m["resultType"]; !exists {
			m["resultType"] = "complete"
		}
	}
	return v
}

func errResponse(req rpcRequest, e *rpcError) rpcResponse {
	return rpcResponse{JSONRPC: "2.0", ID: req.responseID(), Error: e}
}

// negotiate 判定版本时代，并校验现代版本的头部一致性。
func (s *Server) negotiate(r *http.Request, req rpcRequest) (era, *rpcError) {
	headerVersion := strings.TrimSpace(r.Header.Get("MCP-Protocol-Version"))
	metaVersion := paramsMetaVersion(req.Params)

	if headerVersion != "" && metaVersion != "" && headerVersion != metaVersion {
		return eraModern, &rpcError{
			Code:    codeHeaderMismatch,
			Message: "Header mismatch: MCP-Protocol-Version 与 _meta 中的版本不一致",
		}
	}

	version := metaVersion
	if version == "" {
		version = headerVersion
	}

	var er era
	switch {
	case version == ProtocolModern:
		er = eraModern
	case supportedLegacy[version]:
		er = eraLegacy
	case version != "":
		// 未知版本：按现代客户端处理并返回可支持的版本。
		return eraModern, &rpcError{
			Code:    codeUnsupportedVer,
			Message: "Unsupported protocol version",
			Data: map[string]any{
				"supported": []string{ProtocolModern},
				"requested": version,
			},
		}
	case req.Method == "server/discover":
		er = eraModern
	case req.Method == "initialize":
		er = eraLegacy
	default:
		// 无版本信息：按 2025-03-26 之前的旧版客户端兜底。
		er = eraLegacy
	}

	if er == eraModern {
		if m := r.Header.Get("Mcp-Method"); m != "" && m != req.Method {
			return er, &rpcError{
				Code:    codeHeaderMismatch,
				Message: "Header mismatch: Mcp-Method 与请求体 method 不一致",
			}
		}
		if req.Method == "tools/call" {
			name := callToolName(req.Params)
			if m := decodeHeaderValue(r.Header.Get("Mcp-Name")); m != "" && name != "" && m != name {
				return er, &rpcError{
					Code:    codeHeaderMismatch,
					Message: "Header mismatch: Mcp-Name 与请求体工具名不一致",
				}
			}
		}
	}
	return er, nil
}

func decodeHeaderValue(v string) string {
	v = strings.TrimSpace(v)
	const prefix, suffix = "=?base64?", "?="
	if strings.HasPrefix(v, prefix) && strings.HasSuffix(v, suffix) {
		raw, err := base64.StdEncoding.DecodeString(v[len(prefix) : len(v)-len(suffix)])
		if err == nil {
			return string(raw)
		}
	}
	return v
}

func (s *Server) dispatch(ctx context.Context, er era, sc scope, tok *store.PushToken, target *store.Target, req rpcRequest) (any, *rpcError) {
	switch req.Method {
	case "initialize":
		return s.initialize(sc, tok, target, req), nil

	case "notifications/initialized":
		return nil, nil

	case "server/discover":
		return s.discover(sc, tok, target), nil

	case "ping":
		return map[string]any{}, nil

	case "tools/list":
		return s.listTools(er, sc), nil

	case "tools/call":
		return s.callTool(ctx, er, sc, tok, target, req.Params)
	}
	return nil, &rpcError{Code: codeMethodNotFound, Message: "Method not found: " + req.Method}
}

func (s *Server) initialize(sc scope, tok *store.PushToken, target *store.Target, req rpcRequest) any {
	var p struct {
		ProtocolVersion string `json:"protocolVersion"`
	}
	_ = json.Unmarshal(req.Params, &p)
	version := p.ProtocolVersion
	if !supportedLegacy[version] {
		version = ProtocolLegacyLatest
	}
	return map[string]any{
		"protocolVersion": version,
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"serverInfo":   s.info(sc, tok, target),
		"instructions": s.instructions(sc, tok, target),
	}
}

func (s *Server) discover(sc scope, tok *store.PushToken, target *store.Target) any {
	return map[string]any{
		"resultType":        "complete",
		"supportedVersions": []string{ProtocolModern},
		"capabilities": map[string]any{
			"tools": map[string]any{"listChanged": false},
		},
		"_meta": map[string]any{
			"io.modelcontextprotocol/serverInfo": s.info(sc, tok, target),
		},
		"instructions": s.instructions(sc, tok, target),
		"ttlMs":        3600000,
		"cacheScope":   "private",
	}
}

func (s *Server) listTools(er era, sc scope) any {
	defs := s.tools(sc)
	tools := make([]tool, 0, len(defs))
	for _, d := range defs {
		tools = append(tools, d.def)
	}
	res := map[string]any{"tools": tools}
	if er == eraModern {
		res["resultType"] = "complete"
		res["ttlMs"] = 3600000
		res["cacheScope"] = "private"
	}
	return res
}

func (s *Server) callTool(ctx context.Context, er era, sc scope, tok *store.PushToken, target *store.Target, params json.RawMessage) (any, *rpcError) {
	var p struct {
		Name      string          `json:"name"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(params, &p); err != nil {
		return nil, &rpcError{Code: codeInvalidParams, Message: "tools/call 参数不合法: " + err.Error()}
	}
	if p.Name == "" {
		return nil, &rpcError{Code: codeInvalidParams, Message: "缺少工具名"}
	}

	for _, def := range s.tools(sc) {
		if def.name != p.Name {
			continue
		}
		out, err := def.run(ctx, tok, target, p.Arguments)
		if err != nil {
			var te *toolError
			if errors.As(err, &te) {
				return toolResultOf(err, true, er), nil
			}
			s.log.Error("MCP 工具执行失败", "tool", p.Name, "err", err)
			return toolResultOf(err, true, er), nil
		}
		return toolResultOf(out, false, er), nil
	}
	return nil, &rpcError{Code: codeInvalidParams, Message: "未知工具: " + p.Name}
}

func callToolName(params json.RawMessage) string {
	var p struct {
		Name string `json:"name"`
	}
	_ = json.Unmarshal(params, &p)
	return p.Name
}

func (s *Server) info(sc scope, tok *store.PushToken, target *store.Target) serverInfo {
	name := "qpush"
	if sc == scopeToken && tok != nil {
		suffix := tok.TokenHint
		if tok.Name != "" {
			suffix = sanitizeName(tok.Name) + "-" + tok.TokenHint
		}
		name = "qpush-" + suffix
	}
	return serverInfo{Name: name, Version: s.version}
}

func writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(v)
}
