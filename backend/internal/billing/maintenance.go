package billing

import (
	"context"
	"log"
	"time"
)

type expirationRepository interface {
	ExpireDue(ctx context.Context) ([]string, error)
}

// Maintenance periodically enforces subscription expiry and traffic limits.
type Maintenance struct {
	repo   expirationRepository
	pusher ConfigPusher
}

// NewMaintenance creates a subscription maintenance runner.
func NewMaintenance(repo expirationRepository, pusher ConfigPusher) *Maintenance {
	return &Maintenance{repo: repo, pusher: pusher}
}

// Run enforces due subscriptions immediately and then at the given interval.
func (m *Maintenance) Run(ctx context.Context, interval time.Duration) {
	if interval <= 0 {
		interval = time.Minute
	}
	m.expireDue(ctx)
	ticker := time.NewTicker(interval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			m.expireDue(ctx)
		}
	}
}

func (m *Maintenance) expireDue(ctx context.Context) {
	nodeIDs, err := m.repo.ExpireDue(ctx)
	if err != nil {
		log.Printf("subscription maintenance failed: %v", err)
		return
	}
	if m.pusher == nil {
		return
	}
	for _, nodeID := range nodeIDs {
		if err := m.pusher.PushConfig(ctx, nodeID); err != nil {
			log.Printf("push config after subscription expiry to node %s failed: %v", nodeID, err)
		}
	}
}
