package users

import (
	"context"
	"net/http"
	"net/http/httptest"
	"reflect"
	"strings"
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

func TestCreateRejectsAdminRole(t *testing.T) {
	handler := &Handler{}
	req := httptest.NewRequest(http.MethodPost, "/api/v1/users", strings.NewReader(
		`{"email":"admin@example.com","password":"long-enough-password","role":"admin"}`,
	))
	res := httptest.NewRecorder()

	handler.Create(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}

func TestUpdateRejectsAdminRole(t *testing.T) {
	handler := &Handler{}
	req := httptest.NewRequest(http.MethodPut, "/api/v1/users/user-id", strings.NewReader(
		`{"email":"admin@example.com","role":"admin"}`,
	))
	req.SetPathValue("id", "user-id")
	res := httptest.NewRecorder()

	handler.Update(res, req)

	if res.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusBadRequest)
	}
}
