package agentstream

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vpn-project/backend/internal/nodes"
	"github.com/vpn-project/backend/internal/xray"
)

type fakeHandlerNodeRepository struct {
	node            nodes.Node
	desiredRevision int64
	desiredHash     string
	appliedRevision int64
	appliedHash     string
	lastConfigError *string
}

func (r *fakeHandlerNodeRepository) GetByAPITokenHash(_ context.Context, hash string) (*nodes.Node, error) {
	if r.node.ID == "" || r.node.TokenHash == "" || hash != r.node.TokenHash {
		return nil, nodes.ErrNodeNotFound
	}
	node := r.node
	return &node, nil
}

func (r *fakeHandlerNodeRepository) UpdateStatus(context.Context, string, nodes.Status) error {
	return nil
}

func (r *fakeHandlerNodeRepository) RecordConfigApplied(_ context.Context, _ string, revision int64, hash string) (bool, error) {
	if revision != r.desiredRevision || hash != r.desiredHash {
		return false, nil
	}
	r.appliedRevision = revision
	r.appliedHash = hash
	r.lastConfigError = nil
	return true, nil
}

func (r *fakeHandlerNodeRepository) RecordConfigFailure(_ context.Context, _ string, revision int64, hash, configError string) (bool, error) {
	if revision != r.desiredRevision || hash != r.desiredHash ||
		(revision == r.appliedRevision && hash == r.appliedHash) {
		return false, nil
	}
	r.lastConfigError = &configError
	return true, nil
}

func TestServeHTTPPushesConfigAfterHello(t *testing.T) {
	const token = "test-agent-token"
	node := testNode()
	node.TokenHash = nodes.HashToken(token)
	authRepo := &fakeHandlerNodeRepository{node: node}
	configRepo := &fakeConfigNodeRepository{node: node}
	hub := NewHub().
		WithRepository(configRepo).
		WithDevicesRepository(&fakeConfigDeviceRepository{})
	server := httptest.NewServer(NewHandler(hub, authRepo, nil, nil, nil))
	defer server.Close()

	conn, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("connect agent websocket: %v", err)
	}
	defer conn.Close()
	if err := conn.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set websocket deadline: %v", err)
	}
	if err := conn.WriteJSON(Message{
		Type: MessageTypeHello,
		Payload: map[string]any{
			"token":     token,
			"public_ip": "192.0.2.10",
			"version":   "test",
		},
	}); err != nil {
		t.Fatalf("send hello: %v", err)
	}

	var msg Message
	if err := conn.ReadJSON(&msg); err != nil {
		t.Fatalf("read initial config: %v", err)
	}
	hash := assertConfigMessage(t, msg, 1)
	if configRepo.node.DesiredRevision != 1 || configRepo.node.DesiredHash != hash {
		t.Fatalf("stored desired config = revision %d hash %q, want revision 1 hash %q",
			configRepo.node.DesiredRevision, configRepo.node.DesiredHash, hash)
	}
}

func TestSendConfigFullQueueClosesConnectionAndReconnectDeliversLatest(t *testing.T) {
	serverConnCh := make(chan *websocket.Conn, 1)
	releaseServer := make(chan struct{})
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		conn, err := upgrader.Upgrade(w, r, nil)
		if err != nil {
			return
		}
		serverConnCh <- conn
		<-releaseServer
	}))
	defer server.Close()
	defer close(releaseServer)

	client, _, err := websocket.DefaultDialer.Dial("ws"+strings.TrimPrefix(server.URL, "http"), nil)
	if err != nil {
		t.Fatalf("connect websocket pair: %v", err)
	}
	defer client.Close()
	var serverConn *websocket.Conn
	select {
	case serverConn = <-serverConnCh:
	case <-time.After(5 * time.Second):
		t.Fatal("timed out waiting for server websocket")
	}

	repo := &fakeConfigNodeRepository{node: testNode()}
	hub := NewHub().WithRepository(repo)
	agent := &Agent{NodeID: "node-1", Conn: serverConn, Send: make(chan Message, 16)}
	hub.Register(agent)
	clients := []xray.Client{{ID: "first-client"}}
	if err := hub.sendConfig(context.Background(), "node-1", repo.node, clients); err != nil {
		t.Fatalf("queue initial config: %v", err)
	}
	oldHash := repo.node.DesiredHash
	for len(agent.Send) < cap(agent.Send) {
		agent.Send <- Message{Type: MessageTypePing}
	}

	clients = append(clients, xray.Client{ID: "latest-client"})
	if err := hub.sendConfig(context.Background(), "node-1", repo.node, clients); err == nil {
		t.Fatal("full config queue unexpectedly accepted a message")
	}
	if repo.node.DesiredRevision != 2 || repo.node.DesiredHash == "" || repo.node.DesiredHash == oldHash {
		t.Fatalf("latest desired config was not persisted: revision=%d hash=%q", repo.node.DesiredRevision, repo.node.DesiredHash)
	}
	latestHash := repo.node.DesiredHash
	if err := client.SetReadDeadline(time.Now().Add(5 * time.Second)); err != nil {
		t.Fatalf("set client deadline: %v", err)
	}
	if _, _, err := client.ReadMessage(); err == nil {
		t.Fatal("full config queue did not close the websocket connection")
	}

	if !hub.Unregister(agent) {
		t.Fatal("failed to unregister disconnected agent")
	}
	replacement := &Agent{NodeID: "node-1", Send: make(chan Message, 1)}
	hub.Register(replacement)
	if err := hub.sendConfig(context.Background(), "node-1", repo.node, clients); err != nil {
		t.Fatalf("push latest config after reconnect: %v", err)
	}
	msg := receiveConfigMessage(t, replacement)
	if hash := assertConfigMessage(t, msg, 2); hash != latestHash {
		t.Fatalf("reconnect hash = %q, want latest desired %q", hash, latestHash)
	}
}

func TestHandleConfigAck(t *testing.T) {
	oldHash := strings.Repeat("a", 64)
	currentHash := strings.Repeat("b", 64)
	repo := &fakeHandlerNodeRepository{
		desiredRevision: 2,
		desiredHash:     currentHash,
		appliedRevision: 1,
		appliedHash:     oldHash,
	}
	handler := &Handler{repo: repo}

	if err := handler.handleConfigAck("node-1", map[string]any{
		"revision": 1,
		"hash":     oldHash,
		"status":   "applied",
	}); err != nil {
		t.Fatalf("handle stale ack: %v", err)
	}
	if repo.appliedRevision != 1 || repo.appliedHash != oldHash {
		t.Fatal("stale applied ack changed repository state")
	}

	if err := handler.handleConfigAck("node-1", map[string]any{
		"revision": 2,
		"hash":     currentHash,
		"status":   "failed",
		"error":    "invalid config",
	}); err != nil {
		t.Fatalf("handle failed ack: %v", err)
	}
	if repo.lastConfigError == nil || *repo.lastConfigError != "invalid config" {
		t.Fatalf("last config error = %v, want invalid config", repo.lastConfigError)
	}
	if repo.appliedRevision != 1 || repo.appliedHash != oldHash {
		t.Fatal("failed ack changed the last applied config")
	}

	if err := handler.handleConfigAck("node-1", map[string]any{
		"revision": float64(2),
		"hash":     currentHash,
		"status":   "applied",
	}); err != nil {
		t.Fatalf("handle applied ack: %v", err)
	}
	if repo.appliedRevision != 2 || repo.appliedHash != currentHash || repo.lastConfigError != nil {
		t.Fatalf("applied state = revision %d hash %q error %v", repo.appliedRevision, repo.appliedHash, repo.lastConfigError)
	}

	if err := handler.handleConfigAck("node-1", map[string]any{
		"revision": 2,
		"hash":     currentHash,
		"status":   "failed",
		"error":    "late failure",
	}); err != nil {
		t.Fatalf("handle failure after applied: %v", err)
	}
	if repo.lastConfigError != nil {
		t.Fatalf("failure after terminal applied stored error %q", *repo.lastConfigError)
	}
}

func TestHandleConfigAckFailedDefaultsErrorAndValidatesPayload(t *testing.T) {
	hash := strings.Repeat("c", 64)
	repo := &fakeHandlerNodeRepository{desiredRevision: 1, desiredHash: hash}
	handler := &Handler{repo: repo}

	if err := handler.handleConfigAck("node-1", map[string]any{
		"revision": 1,
		"hash":     hash,
		"status":   "failed",
	}); err != nil {
		t.Fatalf("handle failed ack without error: %v", err)
	}
	if repo.lastConfigError == nil || *repo.lastConfigError == "" {
		t.Fatal("failed ack without error did not store a useful message")
	}

	if err := handler.handleConfigAck("node-1", map[string]any{
		"revision": 0,
		"hash":     hash,
		"status":   "applied",
	}); err == nil {
		t.Fatal("invalid ack was accepted")
	}
}
