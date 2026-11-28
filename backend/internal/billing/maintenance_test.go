package billing

import (
	"context"
	"reflect"
	"testing"
)

type fakeExpirationRepository struct {
	nodeIDs []string
}

func (f fakeExpirationRepository) ExpireDue(context.Context) ([]string, error) {
	return f.nodeIDs, nil
}

type maintenanceConfigPusher struct {
	nodeIDs []string
}

func (f *maintenanceConfigPusher) PushConfig(_ context.Context, nodeID string) error {
	f.nodeIDs = append(f.nodeIDs, nodeID)
	return nil
}

func TestMaintenancePushesAffectedNodes(t *testing.T) {
	pusher := &maintenanceConfigPusher{}
	maintenance := NewMaintenance(fakeExpirationRepository{nodeIDs: []string{"node-fi", "node-ru"}}, pusher)

	maintenance.expireDue(context.Background())

	if !reflect.DeepEqual(pusher.nodeIDs, []string{"node-fi", "node-ru"}) {
		t.Fatalf("pushed nodes = %v", pusher.nodeIDs)
	}
}
