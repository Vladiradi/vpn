package middleware

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestLimitAuthRequests(t *testing.T) {
	handler := LimitAuthRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), 2, time.Minute)

	for i := 0; i < 2; i++ {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
		req.Header.Set("X-Forwarded-For", "198.51.100.10, 203.0.113.20")
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, req)
		if res.Code != http.StatusOK {
			t.Fatalf("request %d status = %d", i+1, res.Code)
		}
	}

	req := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	req.Header.Set("X-Forwarded-For", "198.51.100.10, 203.0.113.20")
	res := httptest.NewRecorder()
	handler.ServeHTTP(res, req)
	if res.Code != http.StatusTooManyRequests {
		t.Fatalf("limited request status = %d", res.Code)
	}

	otherIP := httptest.NewRequest(http.MethodPost, "/api/v1/auth/login", nil)
	otherIP.Header.Set("X-Forwarded-For", "203.0.113.21")
	otherRes := httptest.NewRecorder()
	handler.ServeHTTP(otherRes, otherIP)
	if otherRes.Code != http.StatusOK {
		t.Fatalf("other IP status = %d", otherRes.Code)
	}
}

func TestLimitAuthRequestsSkipsOtherRoutes(t *testing.T) {
	handler := LimitAuthRequests(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}), 1, time.Minute)
	for i := 0; i < 2; i++ {
		res := httptest.NewRecorder()
		handler.ServeHTTP(res, httptest.NewRequest(http.MethodGet, "/health", nil))
		if res.Code != http.StatusOK {
			t.Fatalf("health request %d status = %d", i+1, res.Code)
		}
	}
}
