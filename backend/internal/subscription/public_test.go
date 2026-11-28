package subscription

import (
	"testing"
	"time"

	"github.com/vpn-project/backend/internal/billing"
)

func TestSubscriptionUnavailable(t *testing.T) {
	now := time.Now().UTC()
	past := now.Add(-time.Minute)
	future := now.Add(time.Hour)
	limit := int64(100)

	tests := []struct {
		name    string
		sub     *billing.Subscription
		blocked bool
	}{
		{name: "active without limits", sub: &billing.Subscription{Status: billing.StatusActive}},
		{name: "active before expiry", sub: &billing.Subscription{Status: billing.StatusActive, ExpiresAt: &future}},
		{name: "inactive", sub: &billing.Subscription{Status: billing.StatusPending}, blocked: true},
		{name: "expired", sub: &billing.Subscription{Status: billing.StatusActive, ExpiresAt: &past}, blocked: true},
		{name: "below traffic limit", sub: &billing.Subscription{Status: billing.StatusActive, TrafficLimitBytes: &limit, TotalTrafficBytes: 99}},
		{name: "at traffic limit", sub: &billing.Subscription{Status: billing.StatusActive, TrafficLimitBytes: &limit, TotalTrafficBytes: 100}, blocked: true},
		{name: "over traffic limit", sub: &billing.Subscription{Status: billing.StatusActive, TrafficLimitBytes: &limit, TotalTrafficBytes: 101}, blocked: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			blocked := subscriptionUnavailable(tt.sub, now) != ""
			if blocked != tt.blocked {
				t.Fatalf("blocked = %v, want %v", blocked, tt.blocked)
			}
		})
	}
}
