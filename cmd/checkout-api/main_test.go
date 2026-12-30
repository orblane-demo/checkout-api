package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestCheckoutHealthOrderAndLookup(t *testing.T) {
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

	// Read back stored order via GET /orders/{id}.
	getRec := httptest.NewRecorder()
	mux.ServeHTTP(getRec, httptest.NewRequest(http.MethodGet, "/orders/"+out["orderId"], nil))
	if getRec.Code != http.StatusOK {
		t.Fatalf("expected 200 on GET /orders/{id}, got %d", getRec.Code)
	}
	var lookedUp storedOrder
	if err := json.NewDecoder(getRec.Body).Decode(&lookedUp); err != nil {
		t.Fatalf("decode lookup: %v", err)
	}
	if lookedUp.OrderID != out["orderId"] || lookedUp.SKU != "demo-widget-1" || lookedUp.Quantity != 2 || lookedUp.Status != "completed" {
		t.Fatalf("unexpected lookup payload: %+v", lookedUp)
	}

	// Unknown and invalid order IDs are refused cleanly.
	missingRec := httptest.NewRecorder()
	mux.ServeHTTP(missingRec, httptest.NewRequest(http.MethodGet, "/orders/ord-does-not-exist", nil))
	if missingRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 for unknown order, got %d", missingRec.Code)
	}
	invalidRec := httptest.NewRecorder()
	mux.ServeHTTP(invalidRec, httptest.NewRequest(http.MethodGet, "/orders/not-an-order!", nil))
	if invalidRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400 for malformed order id, got %d", invalidRec.Code)
	}
}

func TestOrderStoreEvictsOldestBeyond200(t *testing.T) {
	store := newOrderStore(maxStoredOrders)
	for i := 0; i < maxStoredOrders+5; i++ {
		store.put(storedOrder{
			OrderID:   fmt.Sprintf("ord-ring-%03d", i),
			SKU:       "demo-widget-1",
			Quantity:  1,
			OrderDate: "2026-12-30",
			Status:    "completed",
		})
	}
	if _, ok := store.get("ord-ring-000"); ok {
		t.Fatalf("expected oldest order ord-ring-000 to be evicted")
	}
	if _, ok := store.get("ord-ring-004"); ok {
		t.Fatalf("expected ord-ring-004 to be evicted")
	}
	if _, ok := store.get("ord-ring-005"); !ok {
		t.Fatalf("expected ord-ring-005 to remain in bounded history")
	}
	if _, ok := store.get(fmt.Sprintf("ord-ring-%03d", maxStoredOrders+4)); !ok {
		t.Fatalf("expected newest order to remain in bounded history")
	}
}

func TestMetricsEndpoint(t *testing.T) {
	downstream := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusAccepted)
	}))
	defer downstream.Close()

	metrics := newMetricsRegistry("checkout-api", "sha-test456")
	handler := metrics.wrap(newMux(downstream.URL, downstream.Client()))
	metricsMux := newMetricsMux(metrics)

	// App server must not expose /metrics and must collapse unknown paths to "unmatched".
	appMetricsRec := httptest.NewRecorder()
	handler.ServeHTTP(appMetricsRec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if appMetricsRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on app /metrics, got %d", appMetricsRec.Code)
	}

	unknownRec := httptest.NewRecorder()
	handler.ServeHTTP(unknownRec, httptest.NewRequest(http.MethodGet, "/v1/checkout/orders/ord-secret-99", nil))
	if unknownRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown route, got %d", unknownRec.Code)
	}

	unknownOrderRec := httptest.NewRecorder()
	handler.ServeHTTP(unknownOrderRec, httptest.NewRequest(http.MethodGet, "/orders/ord-secret-99", nil))
	if unknownOrderRec.Code != http.StatusNotFound {
		t.Fatalf("expected 404 on unknown order, got %d", unknownOrderRec.Code)
	}

	badRec := httptest.NewRecorder()
	handler.ServeHTTP(badRec, httptest.NewRequest(http.MethodPost, "/v1/checkout/orders", bytes.NewBufferString(`{"sku":"bad!","quantity":1}`)))
	if badRec.Code != http.StatusBadRequest {
		t.Fatalf("expected 400, got %d", badRec.Code)
	}

	okRec := httptest.NewRecorder()
	handler.ServeHTTP(okRec, httptest.NewRequest(http.MethodPost, "/v1/checkout/orders", bytes.NewBufferString(`{"sku":"demo-widget-1","quantity":1}`)))
	if okRec.Code != http.StatusAccepted {
		t.Fatalf("expected 202, got %d", okRec.Code)
	}

	rec := httptest.NewRecorder()
	metricsMux.ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/metrics", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("expected 200 on metrics /metrics, got %d", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{
		`shop_build_info{service="checkout-api",release="sha-test456"} 1`,
		`shop_http_requests_total{service="checkout-api",method="GET",route="/orders/{id}",status_class="4xx"} 1`,
		`shop_http_requests_total{service="checkout-api",method="POST",route="/v1/checkout/orders",status_class="2xx"} 1`,
		`shop_http_requests_total{service="checkout-api",method="POST",route="/v1/checkout/orders",status_class="4xx"} 1`,
		`shop_http_requests_total{service="checkout-api",method="GET",route="unmatched",status_class="4xx"} 2`,
		`shop_http_request_duration_seconds_bucket{service="checkout-api",route="/v1/checkout/orders",le="+Inf"} 2`,
		`shop_http_request_duration_seconds_count{service="checkout-api",route="/v1/checkout/orders"} 2`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("metrics output missing %q:\n%s", want, body)
		}
	}
	if strings.Contains(body, "ord-secret-99") || strings.Contains(body, "demo-widget-1") {
		t.Fatalf("metrics output leaked order or SKU data:\n%s", body)
	}
}
