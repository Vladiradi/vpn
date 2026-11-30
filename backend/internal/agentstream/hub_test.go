package agentstream

import (
	"context"
	"sync/atomic"
	"testing"
	"time"

	"github.com/vpn-project/backend/internal/devices"
	"github.com/vpn-project/backend/internal/nodes"
	"github.com/vpn-project/backend/internal/xray"
)

type fakeConfigNodeRepository struct {
	node nodes.Node
}

func (r *fakeConfigNodeRepository) GetByID(_ context.Context, id string) (*nodes.Node, error) {
	if id != r.node.ID {
		return nil, nodes.ErrNodeNotFound
	}
	node := r.node
	return &node, nil
}

func (r *fakeConfigNodeRepository) SetDesiredConfig(_ context.Context, id, hash string) (int64, error) {
	if id != r.node.ID {
		return 0, nodes.ErrNodeNotFound
	}
	if r.node.DesiredHash != hash {
		r.node.DesiredRevision++
		r.node.DesiredHash = hash
	}
	return r.node.DesiredRevision, nil
}

type blockingConfigNodeRepository struct {
	fake          *fakeConfigNodeRepository
	calls         int32
	firstStarted  chan struct{}
	secondStarted chan struct{}
	releaseFirst  chan struct{}
}

func (r *blockingConfigNodeRepository) GetByID(ctx context.Context, id string) (*nodes.Node, error) {
	return r.fake.GetByID(ctx, id)
}

func (r *blockingConfigNodeRepository) SetDesiredConfig(ctx context.Context, id, hash string) (int64, error) {
	switch atomic.AddInt32(&r.calls, 1) {
	case 1:
		close(r.firstStarted)
		<-r.releaseFirst
	case 2:
		close(r.secondStarted)
	}
	return r.fake.SetDesiredConfig(ctx, id, hash)
}

type fakeConfigDeviceRepository struct {
	devices []devices.Device
}

func (r *fakeConfigDeviceRepository) ListByNode(context.Context, string) ([]devices.Device, error) {
	return r.devices, nil
}

func testNode() nodes.Node {
	dest := "www.microsoft.com"
	privateKey := "private-key"
	return nodes.Node{
		ID:                "node-1",
		RealityDest:       &dest,
		RealityPrivateKey: &privateKey,
		RealityShortIDs:   []string{"0123456789abcdef"},
	}
}

func TestSendConfigRevisionAndHash(t *testing.T) {
	repo := &fakeConfigNodeRepository{node: testNode()}
	hub := NewHub().WithRepository(repo)
	agent := &Agent{NodeID: "node-1", Send: make(chan Message, 4)}
	hub.Register(agent)
	clients := []xray.Client{{ID: "a0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"}}

	if err := hub.sendConfig(context.Background(), "node-1", repo.node, clients); err != nil {
		t.Fatalf("send first config: %v", err)
	}
	first := receiveConfigMessage(t, agent)
	firstHash := assertConfigMessage(t, first, 1)

	if err := hub.sendConfig(context.Background(), "node-1", repo.node, clients); err != nil {
		t.Fatalf("resend unchanged config: %v", err)
	}
	second := receiveConfigMessage(t, agent)
	if secondHash := assertConfigMessage(t, second, 1); secondHash != firstHash {
		t.Fatalf("unchanged config hash = %q, want %q", secondHash, firstHash)
	}
	if repo.node.DesiredRevision != 1 {
		t.Fatalf("unchanged config revision = %d, want 1", repo.node.DesiredRevision)
	}

	clients = append(clients, xray.Client{ID: "b0eebc99-9c0b-4ef8-bb6d-6bb9bd380a11"})
	if err := hub.sendConfig(context.Background(), "node-1", repo.node, clients); err != nil {
		t.Fatalf("send changed config: %v", err)
	}
	third := receiveConfigMessage(t, agent)
	if thirdHash := assertConfigMessage(t, third, 2); thirdHash == firstHash {
		t.Fatal("changed config retained the previous hash")
	}
}

func TestSendConfigSerializesRevisionAndQueueOrderPerNode(t *testing.T) {
	repo := &blockingConfigNodeRepository{
		fake:          &fakeConfigNodeRepository{node: testNode()},
		firstStarted:  make(chan struct{}),
		secondStarted: make(chan struct{}),
		releaseFirst:  make(chan struct{}),
	}
	hub := NewHub().WithRepository(repo)
	agent := &Agent{NodeID: "node-1", Send: make(chan Message, 2)}
	hub.Register(agent)
	clients := []xray.Client{{ID: "client-1"}}
	secondNode := testNode()
	secondDest := "www.example.com"
	secondNode.RealityDest = &secondDest
	errs := make(chan error, 2)

	go func() {
		errs <- hub.sendConfig(context.Background(), "node-1", repo.fake.node, clients)
	}()
	select {
	case <-repo.firstStarted:
	case <-time.After(5 * time.Second):
		t.Fatal("first config did not reach SetDesiredConfig")
	}
	go func() {
		errs <- hub.sendConfig(context.Background(), "node-1", secondNode, clients)
	}()

	secondEnteredEarly := false
	select {
	case <-repo.secondStarted:
		secondEnteredEarly = true
	case <-time.After(50 * time.Millisecond):
	}
	close(repo.releaseFirst)
	for i := 0; i < 2; i++ {
		if err := <-errs; err != nil {
			t.Fatalf("concurrent send config: %v", err)
		}
	}
	if secondEnteredEarly {
		t.Fatal("second config entered SetDesiredConfig while first config was in flight")
	}

	firstHash := assertConfigMessage(t, receiveConfigMessage(t, agent), 1)
	secondHash := assertConfigMessage(t, receiveConfigMessage(t, agent), 2)
	if firstHash == secondHash || repo.fake.node.DesiredHash != secondHash {
		t.Fatalf("config queue order is not oldest to latest: first=%q second=%q desired=%q",
			firstHash, secondHash, repo.fake.node.DesiredHash)
	}
}

func TestSendConfigEmptyClientsReusesRevision(t *testing.T) {
	repo := &fakeConfigNodeRepository{node: testNode()}
	hub := NewHub().WithRepository(repo)
	agent := &Agent{NodeID: "node-1", Send: make(chan Message, 2)}
	hub.Register(agent)

	for i := 0; i < 2; i++ {
		if err := hub.sendConfig(context.Background(), "node-1", repo.node, []xray.Client{}); err != nil {
			t.Fatalf("send empty-node config %d: %v", i+1, err)
		}
	}
	first := receiveConfigMessage(t, agent)
	firstHash := assertConfigMessage(t, first, 1)
	second := receiveConfigMessage(t, agent)
	if secondHash := assertConfigMessage(t, second, 1); secondHash != firstHash {
		t.Fatalf("empty-node reconnect changed hash from %q to %q", firstHash, secondHash)
	}
	if repo.node.DesiredRevision != 1 {
		t.Fatalf("empty-node reconnect advanced revision to %d", repo.node.DesiredRevision)
	}
}

func TestPushConfigLoadsClientsAndStoresDesiredRevisionWhenOffline(t *testing.T) {
	repo := &fakeConfigNodeRepository{node: testNode()}
	hub := NewHub().
		WithRepository(repo).
		WithDevicesRepository(&fakeConfigDeviceRepository{devices: []devices.Device{{UUID: "client-1"}}})

	if err := hub.PushConfig(context.Background(), "node-1"); err == nil {
		t.Fatal("PushConfig succeeded without a connected agent")
	}
	if repo.node.DesiredRevision != 1 || repo.node.DesiredHash == "" {
		t.Fatalf("desired config was not stored before send: revision=%d hash=%q", repo.node.DesiredRevision, repo.node.DesiredHash)
	}

	agent := &Agent{NodeID: "node-1", Send: make(chan Message, 1)}
	hub.Register(agent)
	if err := hub.PushConfig(context.Background(), "node-1"); err != nil {
		t.Fatalf("PushConfig: %v", err)
	}
	msg := receiveConfigMessage(t, agent)
	assertConfigMessage(t, msg, 1)
	config := msg.Payload["xray_config"].(map[string]any)
	inbounds := config["inbounds"].([]map[string]any)
	settings := inbounds[0]["settings"].(map[string]any)
	configuredClients := settings["clients"].([]map[string]any)
	if len(configuredClients) != 1 || configuredClients[0]["id"] != "client-1" {
		t.Fatalf("configured clients = %+v, want client-1", configuredClients)
	}
}

func TestHubStaleUnregisterDoesNotRemoveReplacement(t *testing.T) {
	hub := NewHub()
	oldAgent := &Agent{NodeID: "node-1", Send: make(chan Message, 1)}
	replacement := &Agent{NodeID: "node-1", Send: make(chan Message, 1)}
	hub.Register(oldAgent)
	hub.Register(replacement)

	if _, ok := <-oldAgent.Send; ok {
		t.Fatal("replaced agent send channel remains open")
	}
	if hub.Unregister(oldAgent) {
		t.Fatal("stale Unregister reported removal")
	}
	current, ok := hub.Get("node-1")
	if !ok || current != replacement {
		t.Fatal("stale Unregister removed or replaced the current agent")
	}
	select {
	case _, ok := <-replacement.Send:
		t.Fatalf("replacement channel received a message or closed: open=%t", ok)
	default:
	}

	if !hub.Unregister(replacement) {
		t.Fatal("current Unregister did not remove the agent")
	}
	if _, ok := hub.Get("node-1"); ok {
		t.Fatal("unregistered agent remains in hub")
	}
}

func receiveConfigMessage(t *testing.T, agent *Agent) Message {
	t.Helper()
	select {
	case msg := <-agent.Send:
		return msg
	default:
		t.Fatal("config message was not queued")
		return Message{}
	}
}

func assertConfigMessage(t *testing.T, msg Message, revision int64) string {
	t.Helper()
	if msg.Type != MessageTypeConfig {
		t.Fatalf("message type = %q, want %q", msg.Type, MessageTypeConfig)
	}
	if msg.Payload["node_id"] != "node-1" {
		t.Fatalf("config node = %v, want node-1", msg.Payload["node_id"])
	}
	switch got := msg.Payload["revision"].(type) {
	case int64:
		if got != revision {
			t.Fatalf("config revision = %d, want %d", got, revision)
		}
	case float64:
		if got != float64(revision) {
			t.Fatalf("config revision = %v, want %d", got, revision)
		}
	default:
		t.Fatalf("config revision has type %T", msg.Payload["revision"])
	}
	hash, ok := msg.Payload["hash"].(string)
	if !ok || len(hash) != 64 {
		t.Fatalf("config hash = %v", msg.Payload["hash"])
	}
	config, ok := msg.Payload["xray_config"].(map[string]any)
	if !ok {
		t.Fatalf("xray_config has type %T", msg.Payload["xray_config"])
	}
	computedHash, err := HashXRayConfig(config)
	if err != nil {
		t.Fatalf("hash payload config: %v", err)
	}
	if computedHash != hash {
		t.Fatalf("payload hash = %q, computed %q", hash, computedHash)
	}
	return hash
}
