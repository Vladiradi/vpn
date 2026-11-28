package users

import (
	"context"
	"reflect"
	"testing"
)

type fakeDeviceRevoker struct {
	userID  string
	nodeIDs []string
}

func (f *fakeDeviceRevoker) RevokeAllForUser(_ context.Context, userID string) ([]string, error) {
	f.userID = userID
	return f.nodeIDs, nil
}

type fakeConfigPusher struct {
	nodeIDs []string
}

func (f *fakeConfigPusher) PushConfig(_ context.Context, nodeID string) error {
	f.nodeIDs = append(f.nodeIDs, nodeID)
	return nil
}

func TestRevokeVPNAccessPushesEveryAffectedNode(t *testing.T) {
	revoker := &fakeDeviceRevoker{nodeIDs: []string{"node-fi", "node-de"}}
	pusher := &fakeConfigPusher{}
	handler := &Handler{deviceRepo: revoker, pusher: pusher}

	handler.revokeVPNAccess(context.Background(), "user-id")

	if revoker.userID != "user-id" {
		t.Fatalf("revoked user = %q, want user-id", revoker.userID)
	}
	if !reflect.DeepEqual(pusher.nodeIDs, []string{"node-fi", "node-de"}) {
		t.Fatalf("pushed nodes = %v", pusher.nodeIDs)
	}
}
