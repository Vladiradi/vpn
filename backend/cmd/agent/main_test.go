package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vpn-project/backend/internal/agent"
	"github.com/vpn-project/backend/internal/agentstream"
)

type recordingMessageWriter struct {
	messages []agentstream.Message
}

func (w *recordingMessageWriter) WriteJSON(value any) error {
	message, ok := value.(agentstream.Message)
	if !ok {
		return fmt.Errorf("unexpected message type %T", value)
	}
	w.messages = append(w.messages, message)
	return nil
}

func TestSendConfigAck(t *testing.T) {
	writer := &recordingMessageWriter{}
	cfg := agent.ConfigPayload{Revision: 12, Hash: strings.Repeat("a", 64)}
	if err := sendConfigAck(writer, cfg, nil); err != nil {
		t.Fatal(err)
	}
	if err := sendConfigAck(writer, cfg, fmt.Errorf("validation failed")); err != nil {
		t.Fatal(err)
	}

	if len(writer.messages) != 2 {
		t.Fatalf("messages = %d", len(writer.messages))
	}
	applied := writer.messages[0]
	if applied.Type != agentstream.MessageTypeConfigAck || applied.Payload["status"] != "applied" || applied.Payload["revision"] != int64(12) {
		t.Fatalf("applied ack = %#v", applied)
	}
	if _, exists := applied.Payload["error"]; exists {
		t.Fatalf("applied ack contains error: %#v", applied.Payload)
	}
	failed := writer.messages[1]
	if failed.Payload["status"] != "failed" || failed.Payload["error"] != "validation failed" || failed.Payload["hash"] != cfg.Hash {
		t.Fatalf("failed ack = %#v", failed)
	}
}

func TestDecodePayloadPreservesRevisionNumber(t *testing.T) {
	payload, err := decodePayload(json.RawMessage(`{"revision":9007199254740993,"hash":"abc","xray_config":{}}`))
	if err != nil {
		t.Fatal(err)
	}
	revision, ok := payload["revision"].(json.Number)
	if !ok || revision.String() != "9007199254740993" {
		t.Fatalf("revision = %#v", payload["revision"])
	}
}

func TestSynchronizedWriterSerializesWebSocketWrites(t *testing.T) {
	const messageCount = 24
	serverResult := make(chan error, 1)
	upgrader := websocket.Upgrader{CheckOrigin: func(*http.Request) bool { return true }}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			serverResult <- err
			return
		}
		defer conn.Close()
		for i := 0; i < messageCount; i++ {
			var message agentstream.Message
			if err := conn.ReadJSON(&message); err != nil {
				serverResult <- err
				return
			}
		}
		serverResult <- nil
	}))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	writer := newSynchronizedWriter(conn)

	var writers sync.WaitGroup
	errors := make(chan error, messageCount)
	for i := 0; i < messageCount; i++ {
		writers.Add(1)
		go func() {
			defer writers.Done()
			errors <- writer.WriteJSON(agentstream.Message{Type: agentstream.MessageTypeHeartbeat})
		}()
	}
	writers.Wait()
	close(errors)
	for err := range errors {
		if err != nil {
			t.Fatalf("WriteJSON() error = %v", err)
		}
	}

	select {
	case err := <-serverResult:
		if err != nil {
			t.Fatalf("server read error = %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for websocket messages")
	}
}

func TestToWebSocketURL(t *testing.T) {
	got, err := toWebSocketURL("https://panel.example.com/base")
	if err != nil {
		t.Fatal(err)
	}
	if got != "wss://panel.example.com/api/v1/nodes/stream" {
		t.Fatalf("URL = %q", got)
	}
}
