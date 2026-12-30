package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckoutHealthAndOrder(t *testing.T) {
	var dispatched map[string]string
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/v1/notifications/dispatch" {
			t.Errorf("unexpected downstream call: %s %s", r.Method, r.URL.Path)
			w.WriteHeader(http.StatusNotFound)
			return
		}
		if err := json.NewDecoder(r.Body).Decode(&dispatched); err != nil {
			t.Errorf("decode downstream payload: %v", err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		w.WriteHeader(http.StatusAccepted)
	}))
	defer downstream.Close()

	mux := newMux(downstream.URL, downstream.Client())

	healthRec := httptest.NewRecorder()
	mux.ServeHTTP(healthRec, httptest.NewRequest(http.MethodGet, "/healthz", nil))
	if healthRec.Code != http.StatusOK {
		t.Fatalf("expected 200, got %d", healthRec.Code)
	}

	for _, badBody := range []string{
		`{"sku":"","quantity":2}`,
		`{"sku":" demo-widget-1 ","quantity":2}`,
		`{"sku":"bad sku!","quantity":2}`,
		`{"sku":"widget-é","quantity":2}`,
	} {
		badRec := httptest.NewRecorder()
		mux.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/v1/checkout/orders", bytes.NewBufferString(badBody)))
		if badRec.Code != http.StatusBadRequest {
			t.Fatalf("expected 400 for %s, got %d", badBody, badRec.Code)
		}
	}

	orderRec := httptest.NewRecorder()
	mux.ServeHTTP(orderRec, httptest.NewRequest(http.MethodPost, "/v1/checkout/orders", bytes.NewBufferString(`{"sku":"demo-widget-1","quantity":2}`)))
	if orderRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", orderRec.Code)
	}
	var out map[string]string
	if err := json.NewDecoder(orderRec.Body).Decode(&out); err != nil {
		t.Fatalf("decode response: %v", err)
	}
	if !strings.HasPrefix(out["orderId"], "ord-") {
		t.Fatalf("unexpected orderId: %q", out["orderId"])
	}
	if dispatched["orderId"] != out["orderId"] || dispatched["sku"] != "demo-widget-1" {
		t.Fatalf("unexpected downstream dispatch: %#v", dispatched)
	}
}
