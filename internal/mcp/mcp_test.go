package mcp

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"

	"qpush/internal/ingest"
	"qpush/internal/store"
)

type fakeQueue struct {
	mu   sync.Mutex
	reqs []string
}

func (q *fakeQueue) Enqueue(reqID string) bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	q.reqs = append(q.reqs, reqID)
	return true
}

func (q *fakeQueue) count() int {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.reqs)
}

type testEnv struct {
	srv    *Server
	mux    *http.ServeMux
	store  *store.Store
	queue  *fakeQueue
	target *store.Target
	token  *store.PushToken
	raw    string
}

func newTestEnv(t *testing.T, adminToken string) *testEnv {
	t.Helper()
	st, err := store.Open(t.TempDir() + "/qpush.db")
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })

	ctx := context.Background()
	target, err := st.EnsureTarget(ctx, store.TypeGroup, "GROUP_OPENID_A", "测试群")
	if err != nil {
		t.Fatalf("ensure target: %v", err)
	}
	raw, err := store.NewRawToken()
	if err != nil {
		t.Fatalf("new token: %v", err)
	}
	tok, err := st.CreateToken(ctx, target.ID, "ci", raw)
	if err != nil {
		t.Fatalf("create token: %v", err)
	}

	q := &fakeQueue{}
	in := ingest.New(st, q, slog.New(slog.NewTextHandler(io.Discard, nil)))
	srv := New(st, in, slog.New(slog.NewTextHandler(io.Discard, nil)), Options{
		AdminToken:     adminToken,
		AllowedOrigins: []string{"https://agent.example"},
		BaseURL:        "https://qpush.example",
		Version:        "test",
	})
	mux := http.NewServeMux()
	srv.Register(mux)

	return &testEnv{srv: srv, mux: mux, store: st, queue: q, target: target, token: tok, raw: raw}
}

func (e *testEnv) post(t *testing.T, path string, body any, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()
	b, err := json.Marshal(body)
	if err != nil {
		t.Fatalf("marshal body: %v", err)
	}
	req := httptest.NewRequest(http.MethodPost, path, bytes.NewReader(b))
	req.Header.Set("Content-Type", "application/json")
	for k, v := range headers {
		req.Header.Set(k, v)
	}
	rec := httptest.NewRecorder()
	e.mux.ServeHTTP(rec, req)
	return rec
}

func rpc(id int, method string, params any) map[string]any {
	m := map[string]any{"jsonrpc": "2.0", "id": id, "method": method}
	if params != nil {
		m["params"] = params
	}
	return m
}

func decodeBody(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	var out map[string]any
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode response %q: %v", rec.Body.String(), err)
	}
	return out
}

func resultMap(t *testing.T, rec *httptest.ResponseRecorder) map[string]any {
	t.Helper()
	body := decodeBody(t, rec)
	if body["error"] != nil {
		t.Fatalf("unexpected rpc error: %v", body["error"])
	}
	res, ok := body["result"].(map[string]any)
	if !ok {
		t.Fatalf("result is not object: %v", body["result"])
	}
	return res
}

func authAdmin() map[string]string {
	return map[string]string{"Authorization": "Bearer admin-token-0123456789"}
}

func modernHeaders(method string) map[string]string {
	return map[string]string{
		"MCP-Protocol-Version": ProtocolModern,
		"Mcp-Method":           method,
	}
}

func modernMeta() map[string]any {
	return map[string]any{
		"_meta": map[string]any{
			"io.modelcontextprotocol/protocolVersion": ProtocolModern,
			"io.modelcontextprotocol/clientInfo": map[string]any{
				"name": "test-client", "version": "1.0",
			},
			"io.modelcontextprotocol/clientCapabilities": map[string]any{},
		},
	}
}

func TestLegacyHandshakeAndTokenSend(t *testing.T) {
	e := newTestEnv(t, "admin-token-0123456789")
	path := "/h/" + e.raw + "/mcp"

	rec := e.post(t, path, rpc(1, "initialize", map[string]any{"protocolVersion": "2025-06-18"}), nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("initialize status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := resultMap(t, rec)
	if res["protocolVersion"] != "2025-06-18" {
		t.Fatalf("protocolVersion=%v", res["protocolVersion"])
	}
	if res["instructions"] == "" {
		t.Fatal("instructions 为空")
	}
	info, _ := res["serverInfo"].(map[string]any)
	if info == nil || !strings.HasPrefix(info["name"].(string), "qpush-ci-") {
		t.Fatalf("serverInfo=%v", res["serverInfo"])
	}

	rec = e.post(t, path, map[string]any{"jsonrpc": "2.0", "method": "notifications/initialized"}, nil)
	if rec.Code != http.StatusAccepted || rec.Body.Len() != 0 {
		t.Fatalf("initialized status=%d body=%q", rec.Code, rec.Body.String())
	}

	rec = e.post(t, path, rpc(2, "tools/list", nil), nil)
	res = resultMap(t, rec)
	if _, ok := res["resultType"]; ok {
		t.Fatal("legacy tools/list 不应带 resultType")
	}
	names := toolNames(t, res)
	for _, want := range []string{"send_message", "list_deliveries", "get_delivery", "get_address"} {
		if !names[want] {
			t.Fatalf("缺少工具 %s: %v", want, names)
		}
	}

	rec = e.post(t, path, rpc(3, "tools/call", map[string]any{
		"name":      "send_message",
		"arguments": map[string]any{"text": "hello"},
	}), nil)
	res = resultMap(t, rec)
	if res["isError"] == true {
		t.Fatalf("send_message 失败: %v", res)
	}
	out := structured(t, res)
	delivery := out["delivery"].(map[string]any)
	reqID, _ := delivery["req_id"].(string)
	if reqID == "" {
		t.Fatalf("缺少 req_id: %v", out)
	}
	if e.queue.count() != 1 {
		t.Fatalf("入队次数=%d", e.queue.count())
	}

	d, err := e.store.GetDelivery(context.Background(), reqID)
	if err != nil {
		t.Fatalf("get delivery: %v", err)
	}
	if d.TokenID != e.token.ID || d.SourceFormat != "mcp" || d.Status != store.StatusQueued {
		t.Fatalf("delivery=%+v", d)
	}

	rec = e.post(t, path, rpc(4, "tools/call", map[string]any{
		"name":      "get_delivery",
		"arguments": map[string]any{"req_id": reqID[:8]},
	}), nil)
	res = resultMap(t, rec)
	if structured(t, res)["req_id"] != reqID {
		t.Fatalf("get_delivery=%v", res)
	}

	rec = e.post(t, path, rpc(5, "tools/call", map[string]any{
		"name":      "send_message",
		"arguments": map[string]any{"text": "a", "markdown": "b"},
	}), nil)
	res = resultMap(t, rec)
	if res["isError"] != true {
		t.Fatalf("互斥字段应报 isError: %v", res)
	}

	// 卡片走同一套 native 校验
	rec = e.post(t, path, rpc(6, "tools/call", map[string]any{
		"name": "send_message",
		"arguments": map[string]any{"card": map[string]any{
			"title": "标题", "description": "描述",
			"url": "https://example.com/a", "pic_url": "https://example.com/b.png",
		}},
	}), nil)
	res = resultMap(t, rec)
	if res["isError"] == true {
		t.Fatalf("卡片发送失败: %v", res)
	}
	cardID := structured(t, res)["delivery"].(map[string]any)["req_id"].(string)
	card, err := e.store.GetDelivery(context.Background(), cardID)
	if err != nil {
		t.Fatal(err)
	}
	if card.MsgType != 8 {
		t.Fatalf("卡片 msg_type=%d", card.MsgType)
	}

	rec = e.post(t, path, rpc(7, "tools/call", map[string]any{
		"name": "send_message",
		"arguments": map[string]any{"card": map[string]any{
			"title": "标题", "description": "描述", "url": "https://example.com/a",
		}},
	}), nil)
	res = resultMap(t, rec)
	if res["isError"] != true {
		t.Fatalf("缺 pic_url 的卡片应报错: %v", res)
	}
}

func TestTokenScopeIsolation(t *testing.T) {
	e := newTestEnv(t, "admin-token-0123456789")

	// 第二个目标与 token
	ctx := context.Background()
	otherTarget, err := e.store.EnsureTarget(ctx, store.TypeUser, "USER_OPENID_B", "其他人")
	if err != nil {
		t.Fatal(err)
	}
	otherRaw, _ := store.NewRawToken()
	if _, err := e.store.CreateToken(ctx, otherTarget.ID, "other", otherRaw); err != nil {
		t.Fatal(err)
	}

	path := "/h/" + e.raw + "/mcp"
	rec := e.post(t, path, rpc(1, "tools/call", map[string]any{
		"name":      "send_message",
		"arguments": map[string]any{"text": "secret"},
	}), nil)
	res := resultMap(t, rec)
	reqID := structured(t, res)["delivery"].(map[string]any)["req_id"].(string)

	otherPath := "/h/" + otherRaw + "/mcp"
	rec = e.post(t, otherPath, rpc(2, "tools/call", map[string]any{
		"name":      "get_delivery",
		"arguments": map[string]any{"req_id": reqID},
	}), nil)
	res = resultMap(t, rec)
	if res["isError"] != true {
		t.Fatalf("跨 token 查询应失败: %v", res)
	}

	rec = e.post(t, otherPath, rpc(3, "tools/call", map[string]any{
		"name":      "list_deliveries",
		"arguments": map[string]any{"limit": 10},
	}), nil)
	res = resultMap(t, rec)
	if structured(t, res)["count"] != float64(0) && structured(t, res)["count"] != 0 {
		t.Fatalf("其它地址不应看到记录: %v", res)
	}
}

func TestModernDiscoverAndCreateConfirm(t *testing.T) {
	e := newTestEnv(t, "admin-token-0123456789")

	params := modernMeta()
	rec := e.post(t, "/mcp", rpc(1, "server/discover", params), tokenHeaders(modernHeaders("server/discover")))
	if rec.Code != http.StatusOK {
		t.Fatalf("discover status=%d body=%s", rec.Code, rec.Body.String())
	}
	res := resultMap(t, rec)
	if res["resultType"] != "complete" {
		t.Fatalf("resultType=%v", res["resultType"])
	}
	versions, _ := res["supportedVersions"].([]any)
	if len(versions) != 1 || versions[0] != ProtocolModern {
		t.Fatalf("supportedVersions=%v", res["supportedVersions"])
	}

	rec = e.post(t, "/mcp", rpc(2, "tools/list", modernMeta()), tokenHeaders(modernHeaders("tools/list")))
	res = resultMap(t, rec)
	if res["resultType"] != "complete" || res["ttlMs"] == nil {
		t.Fatalf("modern tools/list=%v", res)
	}

	// create_token 预览：不得产生副作用
	rec = e.post(t, "/mcp", rpc(3, "tools/call", map[string]any{
		"name":      "create_token",
		"arguments": map[string]any{"openid": "GROUP_OPENID_A", "name": "alert"},
	}), tokenHeaders(modernHeaders("tools/call")))
	res = resultMap(t, rec)
	if structured(t, res)["status"] != "confirmation_required" {
		t.Fatalf("缺少预览: %v", res)
	}
	if _, err := e.store.FindTokenByName(context.Background(), e.target.ID, "alert"); err == nil {
		t.Fatal("预览不应创建 token")
	}

	// confirm 后创建，并返回 URL
	rec = e.post(t, "/mcp", rpc(4, "tools/call", map[string]any{
		"name":      "create_token",
		"arguments": map[string]any{"openid": "GROUP_OPENID_A", "name": "alert", "confirm": true},
	}), tokenHeaders(modernHeaders("tools/call")))
	res = resultMap(t, rec)
	out := structured(t, res)
	if out["status"] != "created" {
		t.Fatalf("创建失败: %v", out)
	}
	if !strings.HasPrefix(out["push_url"].(string), "https://qpush.example/h/") {
		t.Fatalf("push_url=%v", out["push_url"])
	}
	if !strings.HasSuffix(out["mcp_url"].(string), "/mcp") {
		t.Fatalf("mcp_url=%v", out["mcp_url"])
	}

	// 撤销预览 + 确认
	rec = e.post(t, "/mcp", rpc(5, "tools/call", map[string]any{
		"name":      "revoke_token",
		"arguments": map[string]any{"openid": "GROUP_OPENID_A", "name": "alert"},
	}), tokenHeaders(modernHeaders("tools/call")))
	if structured(t, resultMap(t, rec))["status"] != "confirmation_required" {
		t.Fatalf("撤销缺少预览: %v", rec.Body.String())
	}
	rec = e.post(t, "/mcp", rpc(6, "tools/call", map[string]any{
		"name":      "revoke_token",
		"arguments": map[string]any{"openid": "GROUP_OPENID_A", "name": "alert", "confirm": true},
	}), tokenHeaders(modernHeaders("tools/call")))
	out = structured(t, resultMap(t, rec))
	if out["status"] != "revoked" {
		t.Fatalf("撤销失败: %v", out)
	}

	// 现代语义也可以只靠 params._meta 判定（不依赖 HTTP 头）
	callParams := map[string]any{
		"name":      "list_targets",
		"arguments": map[string]any{},
	}
	for k, v := range modernMeta() {
		callParams[k] = v
	}
	rec = e.post(t, "/mcp", rpc(7, "tools/call", callParams), authAdmin())
	res = resultMap(t, rec)
	if res["resultType"] != "complete" {
		t.Fatalf("仅 _meta 的现代调用 resultType=%v", res["resultType"])
	}
}

func TestAuthVersionAndOrigin(t *testing.T) {
	e := newTestEnv(t, "admin-token-0123456789")

	rec := e.post(t, "/mcp", rpc(1, "tools/list", nil), nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("无凭证 status=%d", rec.Code)
	}

	rec = e.post(t, "/mcp", rpc(1, "tools/list", nil), map[string]string{"Authorization": "Bearer wrong-token-0123456789"})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("错误凭证 status=%d", rec.Code)
	}

	rec = e.post(t, "/mcp", rpc(1, "tools/list", nil), tokenHeaders(map[string]string{
		"MCP-Protocol-Version": "1999-01-01",
		"Mcp-Method":           "tools/list",
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("版本不支持 status=%d", rec.Code)
	}
	if decodeBody(t, rec)["error"].(map[string]any)["code"] != float64(codeUnsupportedVer) {
		t.Fatalf("错误码=%v", rec.Body.String())
	}

	rec = e.post(t, "/mcp", rpc(1, "nope", modernMeta()), tokenHeaders(modernHeaders("nope")))
	if rec.Code != http.StatusNotFound {
		t.Fatalf("现代未知方法 status=%d", rec.Code)
	}

	rec = e.post(t, "/mcp", rpc(1, "tools/list", nil), tokenHeaders(map[string]string{"Origin": "https://evil.example"}))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("非法 Origin status=%d", rec.Code)
	}

	rec = e.post(t, "/mcp", rpc(1, "tools/list", nil), tokenHeaders(map[string]string{"Origin": "https://agent.example"}))
	if rec.Code != http.StatusOK {
		t.Fatalf("白名单 Origin status=%d body=%s", rec.Code, rec.Body.String())
	}
	if rec.Header().Get("Access-Control-Allow-Origin") != "https://agent.example" {
		t.Fatalf("缺少 CORS 头: %v", rec.Header())
	}

	// CORS 预检
	opt := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	opt.Header.Set("Origin", "https://agent.example")
	recOpt := httptest.NewRecorder()
	e.mux.ServeHTTP(recOpt, opt)
	if recOpt.Code != http.StatusNoContent || recOpt.Header().Get("Access-Control-Allow-Origin") != "https://agent.example" {
		t.Fatalf("OPTIONS status=%d headers=%v", recOpt.Code, recOpt.Header())
	}
	optBad := httptest.NewRequest(http.MethodOptions, "/mcp", nil)
	optBad.Header.Set("Origin", "https://evil.example")
	recBad := httptest.NewRecorder()
	e.mux.ServeHTTP(recBad, optBad)
	if recBad.Code != http.StatusForbidden {
		t.Fatalf("非法 Origin OPTIONS status=%d", recBad.Code)
	}

	rec = e.post(t, "/mcp", rpc(1, "tools/list", nil), tokenHeaders(map[string]string{
		"MCP-Protocol-Version": ProtocolModern,
		"Mcp-Method":           "tools/call",
	}))
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("Mcp-Method 不一致 status=%d", rec.Code)
	}

	req := httptest.NewRequest(http.MethodGet, "/mcp", nil)
	rec2 := httptest.NewRecorder()
	e.mux.ServeHTTP(rec2, req)
	if rec2.Code != http.StatusMethodNotAllowed {
		t.Fatalf("GET status=%d", rec2.Code)
	}

	// 管理型 MCP 未配置
	disabled := newTestEnv(t, "")
	rec = disabled.post(t, "/mcp", rpc(1, "tools/list", nil), nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("未配置 MCP_TOKEN status=%d", rec.Code)
	}
}

func TestAddressShapeConsistency(t *testing.T) {
	e := newTestEnv(t, "admin-token-0123456789")

	rec := e.post(t, "/h/"+e.raw+"/mcp", rpc(1, "tools/call", map[string]any{
		"name":      "get_address",
		"arguments": map[string]any{},
	}), nil)
	addr := structured(t, resultMap(t, rec))
	for _, key := range []string{"id", "name", "token_hint", "status", "created_at", "target"} {
		if _, ok := addr[key]; !ok {
			t.Fatalf("get_address 缺少字段 %s: %v", key, addr)
		}
	}
	if addr["status"] != "active" {
		t.Fatalf("get_address status=%v", addr["status"])
	}
	target := addr["target"].(map[string]any)
	if target["display_name"] != "测试群" {
		t.Fatalf("display_name=%v", target["display_name"])
	}

	rec = e.post(t, "/mcp", rpc(2, "tools/call", map[string]any{
		"name":      "list_tokens",
		"arguments": map[string]any{},
	}), authAdmin())
	items := structured(t, resultMap(t, rec))["items"].([]any)
	if len(items) == 0 {
		t.Fatal("list_tokens 为空")
	}
	var listed map[string]any
	for _, it := range items {
		m := it.(map[string]any)
		if m["id"] == addr["id"] {
			listed = m
			break
		}
	}
	if listed == nil {
		t.Fatalf("list_tokens 未包含 get_address 的地址: %v", items)
	}
	for _, key := range []string{"id", "name", "token_hint", "status", "created_at", "target"} {
		if _, ok := listed[key]; !ok {
			t.Fatalf("list_tokens 缺少字段 %s: %v", key, listed)
		}
	}
	if listed["token_hint"] != addr["token_hint"] || listed["name"] != addr["name"] {
		t.Fatalf("两个工具字段不一致: addr=%v token=%v", addr, listed)
	}
	if listed["target"].(map[string]any)["display_name"] != "测试群" {
		t.Fatalf("list_tokens 目标结构不一致: %v", listed["target"])
	}
}

func TestGlobalSendAndList(t *testing.T) {
	e := newTestEnv(t, "admin-token-0123456789")

	rec := e.post(t, "/mcp", rpc(1, "tools/call", map[string]any{
		"name":      "send_message",
		"arguments": map[string]any{"target": "group:GROUP_OPENID_A", "markdown": "## hi"},
	}), authAdmin())
	res := resultMap(t, rec)
	if res["isError"] == true {
		t.Fatalf("全局发送失败: %v", res)
	}
	out := structured(t, res)
	reqID := out["delivery"].(map[string]any)["req_id"].(string)

	rec = e.post(t, "/mcp", rpc(2, "tools/call", map[string]any{
		"name":      "list_deliveries",
		"arguments": map[string]any{"target_openid": "GROUP_OPENID_A", "limit": 10},
	}), authAdmin())
	res = resultMap(t, rec)
	items := structured(t, res)["items"].([]any)
	if len(items) != 1 {
		t.Fatalf("全局日志=%v", items)
	}
	if items[0].(map[string]any)["req_id"] != reqID {
		t.Fatalf("日志 req_id 不匹配: %v", items[0])
	}

	// 未采集目标
	rec = e.post(t, "/mcp", rpc(3, "tools/call", map[string]any{
		"name":      "send_message",
		"arguments": map[string]any{"target": "user:NOPE", "text": "x"},
	}), authAdmin())
	if resultMap(t, rec)["isError"] != true {
		t.Fatalf("未采集目标应报错: %v", rec.Body.String())
	}

	rec = e.post(t, "/mcp", rpc(4, "tools/list", nil), authAdmin())
	res = resultMap(t, rec)
	names := toolNames(t, res)
	for _, want := range []string{"send_message", "list_targets", "list_tokens", "create_token", "revoke_token", "list_deliveries", "get_delivery"} {
		if !names[want] {
			t.Fatalf("全局工具缺少 %s: %v", want, names)
		}
	}
}

func tokenHeaders(extra map[string]string) map[string]string {
	h := map[string]string{"Authorization": "Bearer admin-token-0123456789"}
	for k, v := range extra {
		h[k] = v
	}
	return h
}

func toolNames(t *testing.T, res map[string]any) map[string]bool {
	t.Helper()
	raw, ok := res["tools"].([]any)
	if !ok {
		t.Fatalf("tools 不是数组: %v", res["tools"])
	}
	out := make(map[string]bool, len(raw))
	for _, it := range raw {
		m, _ := it.(map[string]any)
		name, _ := m["name"].(string)
		out[name] = true
		if m["inputSchema"] == nil {
			t.Fatalf("工具 %s 缺少 inputSchema", name)
		}
	}
	return out
}

func structured(t *testing.T, res map[string]any) map[string]any {
	t.Helper()
	out, ok := res["structuredContent"].(map[string]any)
	if !ok {
		t.Fatalf("缺少 structuredContent: %v", res)
	}
	return out
}
