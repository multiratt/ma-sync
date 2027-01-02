package ma

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"github.com/gorilla/websocket"

	"ma-rocknix/internal/logging"
)

type wsPending struct {
	ch     chan wsResp
	chunks []json.RawMessage
}

type wsResp struct {
	result json.RawMessage
	err    error
}

// RPCError represents a structured error returned by the Music Assistant server over /ws.
// Callers should not fall back to HTTP when the server already processed and rejected the RPC.
type RPCError struct {
	Code    int
	Details string
}

func (e *RPCError) Error() string {
	return fmt.Sprintf("ma error %d: %s", e.Code, e.Details)
}

// WSClient maintains an authenticated Music Assistant /ws connection with RPC multiplexing
// (including partial chunked array responses) and asynchronous event dispatch.
type WSClient struct {
	baseURL string
	token   string
	skipTLS bool
	onEvent func(Event)

	mu        sync.Mutex
	conn      *websocket.Conn
	connected bool
	pending   map[string]*wsPending
	seq       atomic.Uint64
	stopCh    chan struct{}
	closed    bool
}

func NewWSClient(baseURL, token string, skipTLS bool, onEvent func(Event)) *WSClient {
	return &WSClient{
		baseURL: strings.TrimRight(strings.TrimSpace(baseURL), "/"),
		token:   strings.TrimSpace(token),
		skipTLS: skipTLS,
		onEvent: onEvent,
		pending: map[string]*wsPending{},
		stopCh:  make(chan struct{}),
	}
}

func (w *WSClient) wsURL() (string, error) {
	u, err := url.Parse(w.baseURL)
	if err != nil {
		return "", err
	}
	switch u.Scheme {
	case "https", "wss":
		u.Scheme = "wss"
	default:
		u.Scheme = "ws"
	}
	u.Path = strings.TrimRight(u.Path, "/") + "/ws"
	return u.String(), nil
}

func (w *WSClient) IsConnected() bool {
	w.mu.Lock()
	defer w.mu.Unlock()
	return w.connected && w.conn != nil
}

func (w *WSClient) Connect(ctx context.Context) error {
	target, err := w.wsURL()
	if err != nil {
		return err
	}
	dialer := websocket.Dialer{
		HandshakeTimeout: 12 * time.Second,
		TLSClientConfig:  &tls.Config{InsecureSkipVerify: w.skipTLS},
	}
	hdr := http.Header{}
	hdr.Set("User-Agent", DefaultUserAgent)
	conn, _, err := dialer.DialContext(ctx, target, hdr)
	if err != nil {
		return fmt.Errorf("ws dial %s: %w", target, err)
	}

	// Read initial server info message (optional timeout).
	_ = conn.SetReadDeadline(time.Now().Add(8 * time.Second))
	if _, _, err := conn.ReadMessage(); err != nil {
		_ = conn.Close()
		return fmt.Errorf("ws read server info: %w", err)
	}

	// Authenticate immediately.
	authMsg := map[string]any{
		"command":    "auth",
		"args":       map[string]any{"token": w.token},
		"message_id": "auth-1",
	}
	if err := conn.WriteJSON(authMsg); err != nil {
		_ = conn.Close()
		return fmt.Errorf("ws write auth: %w", err)
	}
	_, raw, err := conn.ReadMessage()
	if err != nil {
		_ = conn.Close()
		return fmt.Errorf("ws read auth resp: %w", err)
	}
	var env struct {
		ErrorCode int    `json:"error_code"`
		Details   string `json:"details"`
		Partial   bool   `json:"partial"`
		MessageID string `json:"message_id"`
	}
	if err := json.Unmarshal(raw, &env); err == nil && env.ErrorCode != 0 {
		_ = conn.Close()
		logging.Error("WS", "auth rejected (%d): %s", env.ErrorCode, env.Details)
		return fmt.Errorf("ws auth rejected (%d): %s", env.ErrorCode, env.Details)
	}
	_ = conn.SetReadDeadline(time.Time{})

	w.mu.Lock()
	w.conn = conn
	w.connected = true
	w.mu.Unlock()

	logging.Info("WS", "connected to %s", target)
	go w.readLoop(conn)
	return nil
}

func (w *WSClient) StartAutoReconnect(ctx context.Context) {
	go func() {
		backoff := 2 * time.Second
		for {
			select {
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			default:
			}
			if !w.IsConnected() {
				if err := w.Connect(ctx); err != nil {
					logging.Warn("WS", "connect failed: %v (retry in %s)", err, backoff)
					select {
					case <-time.After(backoff):
					case <-ctx.Done():
						return
					case <-w.stopCh:
						return
					}
					if backoff < 30*time.Second {
						backoff *= 2
					}
					continue
				}
				backoff = 2 * time.Second
			}
			select {
			case <-time.After(5 * time.Second):
			case <-ctx.Done():
				return
			case <-w.stopCh:
				return
			}
		}
	}()
}

func combinePartialArrays(chunks []json.RawMessage) json.RawMessage {
	var items []json.RawMessage
	for _, ch := range chunks {
		trimmed := bytes.TrimSpace(ch)
		if len(trimmed) == 0 || string(trimmed) == "null" {
			continue
		}
		var arr []json.RawMessage
		if err := json.Unmarshal(trimmed, &arr); err == nil {
			items = append(items, arr...)
		} else {
			items = append(items, trimmed)
		}
	}
	if len(items) == 0 {
		return json.RawMessage("[]")
	}
	out, err := json.Marshal(items)
	if err != nil {
		return chunks[len(chunks)-1]
	}
	return out
}

func (w *WSClient) readLoop(conn *websocket.Conn) {
	var readErr error
	defer func() {
		_ = conn.Close()
		w.mu.Lock()
		wasClosed := w.closed
		if w.conn == conn {
			w.conn = nil
			w.connected = false
		}
		for id, p := range w.pending {
			p.ch <- wsResp{err: fmt.Errorf("websocket disconnected")}
			delete(w.pending, id)
		}
		w.mu.Unlock()
		if !wasClosed && readErr != nil {
			logging.Warn("WS", "disconnected: %v", readErr)
		}
	}()

	for {
		_, data, err := conn.ReadMessage()
		if err != nil {
			readErr = err
			return
		}
		var msg struct {
			MessageID any             `json:"message_id"`
			Result    json.RawMessage `json:"result"`
			Partial   bool            `json:"partial"`
			ErrorCode int             `json:"error_code"`
			Details   string          `json:"details"`
			Event     string          `json:"event"`
			ObjectID  string          `json:"object_id"`
			Data      json.RawMessage `json:"data"`
		}
		if err := json.Unmarshal(data, &msg); err != nil {
			logging.Debug("WS", "unmarshal frame error: %v", err)
			continue
		}
		if msg.Event != "" {
			if w.onEvent != nil {
				ev := Event{
					Event:    msg.Event,
					ObjectID: msg.ObjectID,
					RawData:  append(json.RawMessage(nil), msg.Data...),
				}
				trimmed := bytes.TrimSpace(msg.Data)
				if len(trimmed) > 0 && trimmed[0] == '{' {
					_ = json.Unmarshal(trimmed, &ev.Data)
				}
				w.onEvent(ev)
			}
			continue
		}
		if msg.MessageID != nil {
			idStr := fmt.Sprint(msg.MessageID)
			w.mu.Lock()
			p, ok := w.pending[idStr]
			if !ok {
				w.mu.Unlock()
				continue
			}
			if msg.ErrorCode != 0 {
				delete(w.pending, idStr)
				w.mu.Unlock()
				logging.Error("WS", "rpc id=%s error %d: %s", idStr, msg.ErrorCode, msg.Details)
				p.ch <- wsResp{err: &RPCError{Code: msg.ErrorCode, Details: msg.Details}}
				continue
			}
			if msg.Partial {
				p.chunks = append(p.chunks, append(json.RawMessage(nil), msg.Result...))
				w.mu.Unlock()
				continue
			}
			delete(w.pending, idStr)
			chunks := p.chunks
			w.mu.Unlock()
			res := msg.Result
			if len(chunks) > 0 {
				chunks = append(chunks, msg.Result)
				res = combinePartialArrays(chunks)
			}
			p.ch <- wsResp{result: res}
		}
	}
}

func (w *WSClient) Call(ctx context.Context, command string, args map[string]any) (json.RawMessage, error) {
	id := fmt.Sprintf("m-%d", w.seq.Add(1))
	p := &wsPending{ch: make(chan wsResp, 1)}

	w.mu.Lock()
	if !w.connected || w.conn == nil {
		w.mu.Unlock()
		return nil, fmt.Errorf("ws not connected")
	}
	w.pending[id] = p
	conn := w.conn
	if args == nil {
		args = map[string]any{}
	}
	err := conn.WriteJSON(map[string]any{
		"message_id": id,
		"command":    command,
		"args":       args,
	})
	w.mu.Unlock()
	if err != nil {
		w.mu.Lock()
		delete(w.pending, id)
		w.mu.Unlock()
		return nil, err
	}

	select {
	case resp := <-p.ch:
		return resp.result, resp.err
	case <-ctx.Done():
		w.mu.Lock()
		delete(w.pending, id)
		w.mu.Unlock()
		return nil, ctx.Err()
	}
}

func (w *WSClient) Close() {
	w.mu.Lock()
	if w.closed {
		w.mu.Unlock()
		return
	}
	w.closed = true
	close(w.stopCh)
	conn := w.conn
	w.conn = nil
	w.connected = false
	w.mu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
}
