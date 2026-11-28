package devices

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCreateForMeDoesNotBypassSubscriptionProvisioning(t *testing.T) {
	handler := NewHandler(nil, nil, nil)
	req := httptest.NewRequest(http.MethodPost, "/api/v1/me/devices", strings.NewReader(`{"name":"phone","node_id":"arbitrary-node"}`))
	res := httptest.NewRecorder()

	handler.CreateForMe(res, req)

	if res.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want %d", res.Code, http.StatusForbidden)
	}
}
