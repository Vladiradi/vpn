package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vpn-project/backend/internal/agent"
	"github.com/vpn-project/backend/internal/agentstream"
	"github.com/vpn-project/backend/internal/config"
	"github.com/vpn-project/backend/internal/xray"
)

const (
	defaultXRayBinary     = "/usr/local/bin/xray"
	defaultXRayConfigPath = "/data/xray/config.json"
	writeTimeout          = 10 * time.Second
	configApplyTimeout    = 45 * time.Second
	statsQueryTimeout     = 30 * time.Second
)

type synchronizedWriter struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func newSynchronizedWriter(conn *websocket.Conn) *synchronizedWriter {
	return &synchronizedWriter{conn: conn}
}

func (w *synchronizedWriter) WriteJSON(value any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	if err := w.conn.SetWriteDeadline(time.Now().Add(writeTimeout)); err != nil {
		return err
	}
	return w.conn.WriteJSON(value)
}

func (w *synchronizedWriter) writeClose() error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(writeTimeout))
	return w.conn.WriteMessage(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""))
}

type jsonMessageWriter interface {
	WriteJSON(any) error
}

type incomingMessage struct {
	Type    agentstream.MessageType `json:"type"`
	Payload json.RawMessage         `json:"payload"`
}

func main() {
	cfg := config.Load()

	if cfg.APIMode != "agent" {
		log.Println("warning: API_MODE is not 'agent', running in agent mode anyway")
	}
	if cfg.PanelURL == "" || cfg.NodeToken == "" {
		log.Fatal("PANEL_URL and NODE_TOKEN are required for agent mode")
	}
	wsURL, err := toWebSocketURL(cfg.PanelURL)
	if err != nil {
		log.Fatalf("invalid panel url: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	supervisor := agent.NewSupervisor(agent.SupervisorConfig{
		Binary:        envOrDefault("XRAY_BINARY", defaultXRayBinary),
		ConfigPath:    envOrDefault("XRAY_CONFIG_PATH", defaultXRayConfigPath),
		ManageProcess: os.Getenv("KUBERNETES_MODE") != "1",
	})
	if err := supervisor.Start(); err != nil {
		log.Fatalf("start xray supervisor: %v", err)
	}
	go runHealthServer()

	connectAndServe(ctx, wsURL, cfg.NodeToken, cfg.NodePublicIP, supervisor)
	supervisor.Shutdown()
}

func envOrDefault(name, fallback string) string {
	if value := os.Getenv(name); value != "" {
		return value
	}
	return fallback
}

func runHealthServer() {
	mux := http.NewServeMux()
	mux.HandleFunc("/health", func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(http.StatusOK)
		_, _ = w.Write([]byte(`{"status":"ok","component":"agent"}`))
	})
	log.Println("Agent health server on :8081")
	log.Println(http.ListenAndServe(":8081", mux))
}

func connectAndServe(ctx context.Context, wsURL, token, publicIP string, supervisor *agent.Supervisor) {
	for {
		if err := runConnection(ctx, wsURL, token, publicIP, supervisor); err != nil && ctx.Err() == nil {
			log.Printf("connection ended: %v", err)
		}
		if ctx.Err() != nil {
			return
		}

		log.Println("connection lost, reconnecting in 5s")
		timer := time.NewTimer(5 * time.Second)
		select {
		case <-ctx.Done():
			if !timer.Stop() {
				<-timer.C
			}
			return
		case <-timer.C:
		}
	}
}

func runConnection(ctx context.Context, wsURL, token, publicIP string, supervisor *agent.Supervisor) error {
	log.Printf("connecting to panel: %s", wsURL)
	conn, _, err := websocket.DefaultDialer.DialContext(ctx, wsURL, nil)
	if err != nil {
		return fmt.Errorf("dial failed: %w", err)
	}
	defer conn.Close()
	writer := newSynchronizedWriter(conn)

	if err := writer.WriteJSON(agentstream.Message{
		Type: agentstream.MessageTypeHello,
		Payload: map[string]any{
			"token":     token,
			"public_ip": publicIP,
			"version":   "0.1.0",
		},
	}); err != nil {
		return fmt.Errorf("send hello: %w", err)
	}
	log.Println("connected to panel")

	readResult := make(chan error, 1)
	go func() {
		readResult <- readLoop(ctx, conn, writer, supervisor)
	}()

	heartbeatTicker := time.NewTicker(10 * time.Second)
	statsTicker := time.NewTicker(60 * time.Second)
	defer heartbeatTicker.Stop()
	defer statsTicker.Stop()

	for {
		select {
		case err := <-readResult:
			if err == nil {
				return fmt.Errorf("read loop closed")
			}
			return err
		case <-heartbeatTicker.C:
			if err := writer.WriteJSON(agentstream.Message{
				Type: agentstream.MessageTypeHeartbeat,
				Payload: map[string]any{
					"status": "ok",
				},
			}); err != nil {
				return fmt.Errorf("heartbeat: %w", err)
			}
		case <-statsTicker.C:
			queryCtx, cancel := context.WithTimeout(ctx, statsQueryTimeout)
			err := sendStats(queryCtx, writer, envOrDefault("XRAY_BINARY", defaultXRayBinary))
			cancel()
			if err != nil && ctx.Err() == nil {
				log.Printf("failed to send stats: %v", err)
			}
		case <-ctx.Done():
			_ = writer.writeClose()
			return nil
		}
	}
}

func readLoop(ctx context.Context, conn *websocket.Conn, writer jsonMessageWriter, supervisor *agent.Supervisor) error {
	for {
		var incoming incomingMessage
		if err := conn.ReadJSON(&incoming); err != nil {
			if websocket.IsUnexpectedCloseError(err, websocket.CloseGoingAway, websocket.CloseAbnormalClosure) {
				log.Printf("read error: %v", err)
			}
			return err
		}

		payload, err := decodePayload(incoming.Payload)
		if err != nil {
			if incoming.Type == agentstream.MessageTypeConfig {
				if ackErr := sendConfigAck(writer, agent.ConfigPayload{}, fmt.Errorf("decode config payload: %w", err)); ackErr != nil {
					return fmt.Errorf("send config acknowledgement: %w", ackErr)
				}
				continue
			}
			log.Printf("invalid %s message payload: %v", incoming.Type, err)
			continue
		}

		switch incoming.Type {
		case agentstream.MessageTypeConfig:
			applyCtx, cancel := context.WithTimeout(ctx, configApplyTimeout)
			cfg, applyErr := agent.ParseConfigPayload(payload)
			if applyErr == nil {
				_, applyErr = supervisor.Apply(applyCtx, cfg)
			}
			cancel()
			if err := sendConfigAck(writer, cfg, applyErr); err != nil {
				return fmt.Errorf("send config acknowledgement: %w", err)
			}
			if applyErr != nil {
				log.Printf("config revision %d rejected: %v", cfg.Revision, applyErr)
			} else {
				log.Printf("config revision %d applied", cfg.Revision)
			}
		case agentstream.MessageTypePing:
			// No-op, ping keeps connection alive.
		case agentstream.MessageTypeError:
			payloadJSON, _ := json.Marshal(payload)
			log.Printf("panel error: %s", payloadJSON)
		default:
			log.Printf("unknown message type: %s", incoming.Type)
		}
	}
}

func decodePayload(raw json.RawMessage) (map[string]any, error) {
	if len(raw) == 0 || bytes.Equal(raw, []byte("null")) {
		return map[string]any{}, nil
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.UseNumber()
	var payload map[string]any
	if err := decoder.Decode(&payload); err != nil {
		return nil, err
	}
	return payload, nil
}

func sendConfigAck(writer jsonMessageWriter, cfg agent.ConfigPayload, applyErr error) error {
	status := "applied"
	payload := map[string]any{
		"revision": cfg.Revision,
		"hash":     cfg.Hash,
		"status":   status,
	}
	if applyErr != nil {
		payload["status"] = "failed"
		payload["error"] = applyErr.Error()
	}
	return writer.WriteJSON(agentstream.Message{Type: agentstream.MessageTypeConfigAck, Payload: payload})
}

func sendStats(ctx context.Context, writer jsonMessageWriter, binary string) error {
	stats, err := collectStats(ctx, binary)
	if err != nil {
		return err
	}

	uplink, downlink := xray.AggregateTraffic(stats)
	deviceStats := make([]agentstream.DeviceStat, 0, len(stats))
	for _, stat := range stats {
		deviceStats = append(deviceStats, agentstream.DeviceStat{
			UUID:     stat.UUID,
			Uplink:   stat.Uplink,
			Downlink: stat.Downlink,
		})
	}
	return writer.WriteJSON(agentstream.Message{
		Type: agentstream.MessageTypeStats,
		Payload: map[string]any{
			"uplink":   uplink,
			"downlink": downlink,
			"devices":  deviceStats,
		},
	})
}

func collectStats(ctx context.Context, binary string) ([]xray.TrafficStat, error) {
	return agent.QueryStats(ctx, binary)
}

func toWebSocketURL(input string) (string, error) {
	u, err := url.Parse(input)
	if err != nil {
		return "", err
	}
	if u.Scheme == "https" {
		u.Scheme = "wss"
	} else {
		u.Scheme = "ws"
	}
	u.Path = "/api/v1/nodes/stream"
	return u.String(), nil
}
