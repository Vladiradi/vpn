package agentstream

import (
	"context"
	"fmt"
	"sync"
	"time"

	"github.com/gorilla/websocket"
	"github.com/vpn-project/backend/internal/devices"
	"github.com/vpn-project/backend/internal/nodes"
	"github.com/vpn-project/backend/internal/xray"
)

// Agent represents a connected VPN node agent.
type Agent struct {
	NodeID string
	Conn   *websocket.Conn
	Send   chan Message
}

type configNodeRepository interface {
	GetByID(ctx context.Context, id string) (*nodes.Node, error)
	SetDesiredConfig(ctx context.Context, id, hash string) (int64, error)
}

type configDeviceRepository interface {
	ListByNode(ctx context.Context, nodeID string) ([]devices.Device, error)
}

// Hub manages all connected agents.
type Hub struct {
	mu          sync.RWMutex
	agents      map[string]*Agent // node_id -> agent
	configLocks sync.Map          // node_id -> *sync.Mutex
	nodeRepo    configNodeRepository
	deviceRepo  configDeviceRepository
}

// NewHub creates a new agent hub.
func NewHub() *Hub {
	return &Hub{
		agents: make(map[string]*Agent),
	}
}

// WithRepository returns a hub that can load node configuration from storage.
func (h *Hub) WithRepository(repo configNodeRepository) *Hub {
	h.nodeRepo = repo
	return h
}

// WithDevicesRepository returns a hub that can load devices for XRay client lists.
func (h *Hub) WithDevicesRepository(repo configDeviceRepository) *Hub {
	h.deviceRepo = repo
	return h
}

// Register adds an agent to the hub.
func (h *Hub) Register(a *Agent) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if old, ok := h.agents[a.NodeID]; ok {
		close(old.Send)
		if old.Conn != nil {
			old.Conn.Close()
		}
	}
	h.agents[a.NodeID] = a
}

// Unregister removes an agent if it is still the registered connection for its node.
func (h *Hub) Unregister(agent *Agent) bool {
	h.mu.Lock()
	defer h.mu.Unlock()

	current, ok := h.agents[agent.NodeID]
	if !ok || current != agent {
		return false
	}
	delete(h.agents, agent.NodeID)
	close(agent.Send)
	if agent.Conn != nil {
		agent.Conn.Close()
	}
	return true
}

// Get returns an agent by node ID.
func (h *Hub) Get(nodeID string) (*Agent, bool) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	a, ok := h.agents[nodeID]
	return a, ok
}

// SendConfig pushes a full XRay config message to a specific agent.
func (h *Hub) SendConfig(nodeID string, cfg nodes.Node) bool {
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	return h.sendConfig(ctx, nodeID, cfg, nil) == nil
}

// PushConfig loads a node and its devices from storage, builds the XRay config,
// and sends it to the connected agent. It implements nodes.ConfigPusher.
func (h *Hub) PushConfig(ctx context.Context, nodeID string) error {
	unlock := h.lockConfig(nodeID)
	defer unlock()

	if h.nodeRepo == nil {
		return fmt.Errorf("node repository not configured")
	}

	node, err := h.nodeRepo.GetByID(ctx, nodeID)
	if err != nil {
		return fmt.Errorf("load node: %w", err)
	}

	return h.sendConfigLocked(ctx, nodeID, *node, nil)
}

func (h *Hub) sendConfig(ctx context.Context, nodeID string, node nodes.Node, clients []xray.Client) error {
	unlock := h.lockConfig(nodeID)
	defer unlock()
	return h.sendConfigLocked(ctx, nodeID, node, clients)
}

func (h *Hub) lockConfig(nodeID string) func() {
	value, _ := h.configLocks.LoadOrStore(nodeID, &sync.Mutex{})
	lock := value.(*sync.Mutex)
	lock.Lock()
	return lock.Unlock
}

func (h *Hub) sendConfigLocked(ctx context.Context, nodeID string, node nodes.Node, clients []xray.Client) error {
	if h.nodeRepo == nil {
		return fmt.Errorf("node repository not configured")
	}
	if clients == nil {
		if h.deviceRepo == nil {
			return fmt.Errorf("device repository not configured")
		}
		devs, err := h.deviceRepo.ListByNode(ctx, nodeID)
		if err != nil {
			return fmt.Errorf("load node devices: %w", err)
		}
		clients = make([]xray.Client, 0, len(devs))
		for _, d := range devs {
			clients = append(clients, xray.Client{ID: d.UUID})
		}
	}

	xrayCfg, err := xray.NewConfigBuilder(toXrayNodeConfig(node), clients).Build()
	if err != nil {
		return fmt.Errorf("build XRay config: %w", err)
	}
	hash, err := HashXRayConfig(xrayCfg)
	if err != nil {
		return fmt.Errorf("hash XRay config: %w", err)
	}
	revision, err := h.nodeRepo.SetDesiredConfig(ctx, nodeID, hash)
	if err != nil {
		return fmt.Errorf("store desired config: %w", err)
	}
	if revision <= 0 {
		return fmt.Errorf("store desired config: invalid revision %d", revision)
	}
	if !h.sendConfigPayload(nodeID, ConfigPayload{
		NodeID:     nodeID,
		Revision:   revision,
		Hash:       hash,
		XRayConfig: xrayCfg,
	}) {
		return fmt.Errorf("agent not connected or config queue is full")
	}
	return nil
}

func toXrayNodeConfig(n nodes.Node) xray.NodeConfig {
	cfg := xray.NodeConfig{
		RealityShortIDs: n.RealityShortIDs,
	}
	if n.RealityDest != nil {
		cfg.RealityDest = *n.RealityDest
	}
	if n.RealityPrivateKey != nil {
		cfg.RealityPrivateKey = *n.RealityPrivateKey
	}
	if n.DecoyHost != nil {
		cfg.DecoyHost = *n.DecoyHost
	}
	return cfg
}

func (h *Hub) sendConfigPayload(nodeID string, config ConfigPayload) bool {
	h.mu.RLock()
	defer h.mu.RUnlock()
	a, ok := h.agents[nodeID]
	if !ok {
		return false
	}

	payload := map[string]any{
		"node_id":     config.NodeID,
		"revision":    config.Revision,
		"hash":        config.Hash,
		"xray_config": config.XRayConfig,
	}

	select {
	case a.Send <- Message{Type: MessageTypeConfig, Payload: payload}:
		return true
	default:
		// Force a reconnect so the initial push retries the persisted latest config.
		// The send channel is closed only by Register/Unregister under h.mu.
		if a.Conn != nil {
			_ = a.Conn.Close()
		}
		return false
	}
}

// Broadcast sends a message to all connected agents.
func (h *Hub) Broadcast(msg Message) {
	h.mu.RLock()
	defer h.mu.RUnlock()
	for _, a := range h.agents {
		select {
		case a.Send <- msg:
		default:
		}
	}
}
