package event

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"math/rand"
	"net/http"
	"sync"
	"time"

	"github.com/coder/websocket"

	"qpush/internal/qq"
)

// WebSocket opcode（见官方「通用数据结构」）
const (
	wsOpDispatch       = 0
	wsOpHeartbeat      = 1
	wsOpIdentify       = 2
	wsOpResume         = 6
	wsOpReconnect      = 7
	wsOpInvalidSession = 9
	wsOpHello          = 10
	wsOpHeartbeatACK   = 11
)

// IntentsGroupAndC2C 对应 GROUP_AND_C2C_EVENT (1<<25)。
// 覆盖群 @ 消息、群全量消息、单聊消息、加群/退群等事件。
const IntentsGroupAndC2C uint32 = 1 << 25

// IntentsInteraction 对应 INTERACTION (1<<26)，用于消息按钮回调。
const IntentsInteraction uint32 = 1 << 26

// IntentsDefault 是默认订阅集合。
const IntentsDefault uint32 = IntentsGroupAndC2C | IntentsInteraction

var (
	errReconnect      = errors.New("服务端要求重连")
	errInvalidSession = errors.New("会话失效")
)

// wsPayload 是 WebSocket 上下行的统一结构。
type wsPayload struct {
	ID string          `json:"id,omitempty"`
	Op int             `json:"op"`
	T  string          `json:"t,omitempty"`
	S  int64           `json:"s,omitempty"`
	D  json.RawMessage `json:"d,omitempty"`
}

// WSClient 是常驻的 WebSocket 事件源。
// 它只负责「连接、保活、重连、把事件交给 Router」，不关心业务。
type WSClient struct {
	tokens  *qq.TokenManager
	qq      *qq.Client
	router  *Router
	log     *slog.Logger
	intents uint32

	mu        sync.Mutex
	sessionID string
	lastS     int64

	writeMu sync.Mutex
}

// NewWSClient 创建 WebSocket 事件源。
func NewWSClient(tokens *qq.TokenManager, client *qq.Client, router *Router, log *slog.Logger, intents uint32) *WSClient {
	if intents == 0 {
		intents = IntentsDefault
	}
	return &WSClient{
		tokens:  tokens,
		qq:      client,
		router:  router,
		log:     log,
		intents: intents,
	}
}

// Run 持续运行直到 ctx 结束；内部自动重连与 Resume。
func (w *WSClient) Run(ctx context.Context) error {
	backoff := time.Second
	const maxBackoff = 60 * time.Second

	for {
		if ctx.Err() != nil {
			return nil
		}

		startedAt := time.Now()
		err := w.connectAndServe(ctx)
		if ctx.Err() != nil {
			return nil
		}

		if err != nil {
			w.log.Warn("websocket 连接中断", "err", err)
		}

		// 连接存活较久则重置退避，避免偶发断开后长时间等待
		if time.Since(startedAt) > time.Minute {
			backoff = time.Second
		}

		sleep := backoff + time.Duration(rand.Int63n(int64(backoff/2+1)))
		w.log.Info("准备重连 websocket", "after_ms", sleep.Milliseconds(), "resume", w.hasSession())
		select {
		case <-ctx.Done():
			return nil
		case <-time.After(sleep):
		}

		backoff *= 2
		if backoff > maxBackoff {
			backoff = maxBackoff
		}
	}
}

func (w *WSClient) connectAndServe(ctx context.Context) error {
	token, err := w.tokens.Token(ctx)
	if err != nil {
		return err
	}

	gateway, err := w.qq.Gateway(ctx)
	if err != nil {
		return err
	}

	dialCtx, cancel := context.WithTimeout(ctx, 20*time.Second)
	conn, resp, err := websocket.Dial(dialCtx, gateway, &websocket.DialOptions{
		HTTPHeader: http.Header{"User-Agent": []string{"qpush"}},
	})
	cancel()
	if err != nil {
		if resp != nil {
			return fmt.Errorf("连接 gateway 失败: %w (http %d)", err, resp.StatusCode)
		}
		return fmt.Errorf("连接 gateway 失败: %w", err)
	}
	defer conn.CloseNow()
	defer conn.Close(websocket.StatusNormalClosure, "closing")

	// 1) 等 Hello，拿到心跳间隔
	hello, _, err := w.read(ctx, conn)
	if err != nil {
		return fmt.Errorf("等待 Hello 失败: %w", err)
	}
	if hello.Op != wsOpHello {
		return fmt.Errorf("期望 Hello(op=10)，实际收到 op=%d", hello.Op)
	}
	var helloData struct {
		HeartbeatInterval int64 `json:"heartbeat_interval"`
	}
	_ = json.Unmarshal(hello.D, &helloData)
	interval := time.Duration(helloData.HeartbeatInterval) * time.Millisecond
	if interval <= 0 {
		interval = 45 * time.Second
	}
	w.log.Info("gateway 已连接", "url", gateway, "heartbeat_ms", interval.Milliseconds())

	// 2) 鉴权：有会话就 Resume，否则 Identify
	session, seq := w.sessionState()
	if session != "" {
		w.log.Info("尝试恢复会话", "session_id", session, "seq", seq)
		if err := w.send(ctx, conn, wsOpResume, resumePayload(token, session, seq)); err != nil {
			return err
		}
	} else {
		if err := w.send(ctx, conn, wsOpIdentify, identifyPayload(token, w.intents)); err != nil {
			return err
		}
	}

	// 3) 心跳
	hbCtx, stopHB := context.WithCancel(ctx)
	defer stopHB()
	go w.heartbeatLoop(hbCtx, conn, interval)

	// 4) 读循环
	for {
		p, rawFrame, err := w.read(ctx, conn)
		if err != nil {
			return fmt.Errorf("读取事件失败: %w", err)
		}

		switch p.Op {
		case wsOpDispatch:
			w.setSeq(p.S)
			if p.T == "READY" {
				w.setSessionID(sessionIDFrom(p.D))
				w.log.Info("会话就绪", "session_id", w.SessionID())
			}
			w.router.Route(ctx, Event{
				Source: "websocket",
				ID:     p.ID,
				Op:     p.Op,
				T:      p.T,
				S:      p.S,
				D:      p.D,
				Raw:    rawFrame,
			})
		case wsOpHeartbeatACK:
			// 心跳正常，无需处理
		case wsOpReconnect:
			return errReconnect
		case wsOpInvalidSession:
			w.clearSession()
			return errInvalidSession
		default:
			w.log.Debug("未处理的 opcode", "op", p.Op, "body", string(p.D))
		}
	}
}

func (w *WSClient) heartbeatLoop(ctx context.Context, conn *websocket.Conn, interval time.Duration) {
	ticker := time.NewTicker(interval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			_, seq := w.sessionState()
			if err := w.send(ctx, conn, wsOpHeartbeat, heartbeatPayload(seq)); err != nil {
				w.log.Warn("发送心跳失败", "err", err)
				return
			}
		}
	}
}

func (w *WSClient) read(ctx context.Context, conn *websocket.Conn) (*wsPayload, []byte, error) {
	_, data, err := conn.Read(ctx)
	if err != nil {
		return nil, nil, err
	}
	var p wsPayload
	if err := json.Unmarshal(data, &p); err != nil {
		return nil, data, fmt.Errorf("解析 ws 载荷失败: %w (%s)", err, truncateBytes(data, 256))
	}
	return &p, data, nil
}

func (w *WSClient) send(ctx context.Context, conn *websocket.Conn, op int, payload []byte) error {
	w.writeMu.Lock()
	defer w.writeMu.Unlock()

	// 注意：Identify / Resume 的载荷包含 access_token，绝不能写日志。
	// 这里只记录 opcode 与长度，不记录 body。
	w.log.Debug("ws 发送", "op", op, "bytes", len(payload))
	return conn.Write(ctx, websocket.MessageText, payload)
}

func identifyPayload(token string, intents uint32) []byte {
	body := map[string]any{
		"op": wsOpIdentify,
		"d": map[string]any{
			"token":   "QQBot " + token,
			"intents": intents,
			"shard":   []int{0, 1},
			"properties": map[string]string{
				"$os":      "linux",
				"$browser": "qpush",
				"$device":  "qpush",
			},
		},
	}
	b, _ := json.Marshal(body)
	return b
}

func resumePayload(token, sessionID string, seq int64) []byte {
	body := map[string]any{
		"op": wsOpResume,
		"d": map[string]any{
			"token":      "QQBot " + token,
			"session_id": sessionID,
			"seq":        seq,
		},
	}
	b, _ := json.Marshal(body)
	return b
}

func heartbeatPayload(seq int64) []byte {
	if seq <= 0 {
		// 首次心跳 d 传 null
		return []byte(`{"op":1,"d":null}`)
	}
	b, _ := json.Marshal(map[string]any{"op": wsOpHeartbeat, "d": seq})
	return b
}

func sessionIDFrom(d json.RawMessage) string {
	var probe struct {
		SessionID string `json:"session_id"`
	}
	_ = json.Unmarshal(d, &probe)
	return probe.SessionID
}

func (w *WSClient) sessionState() (string, int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessionID, w.lastS
}

func (w *WSClient) hasSession() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessionID != ""
}

func (w *WSClient) SessionID() string {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.sessionID
}

func (w *WSClient) setSessionID(id string) {
	if id == "" {
		return
	}
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sessionID = id
}

func (w *WSClient) setSeq(s int64) {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.lastS = s
}

func (w *WSClient) clearSession() {
	w.mu.Lock()
	defer w.mu.Unlock()
	w.sessionID = ""
	w.lastS = 0
}
