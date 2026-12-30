package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

const maxStoredOrders = 200

type orderRequest struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
}

type storedOrder struct {
	OrderID    string `json:"orderId"`
	SKU        string `json:"sku"`
	Quantity   int    `json:"quantity"`
	OrderDate  string `json:"orderDate"`
	Status     string `json:"status"`
	RecordedAt string `json:"recordedAt"`
}

type orderStore struct {
	mu    sync.RWMutex
	limit int
	order []string
	items map[string]storedOrder
}

func newOrderStore(limit int) *orderStore {
	if limit <= 0 {
		limit = maxStoredOrders
	}
	return &orderStore{
		limit: limit,
		order: make([]string, 0, limit),
		items: make(map[string]storedOrder, limit),
	}
}

func (s *orderStore) put(o storedOrder) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if _, exists := s.items[o.OrderID]; !exists {
		if len(s.order) >= s.limit {
			oldest := s.order[0]
			delete(s.items, oldest)
			s.order = s.order[1:]
		}
		s.order = append(s.order, o.OrderID)
	}
	s.items[o.OrderID] = o
}

func (s *orderStore) get(id string) (storedOrder, bool) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	o, ok := s.items[id]
	return o, ok
}

func isValidSKU(sku string) bool {
	if len(sku) < 1 || len(sku) > 64 {
		return false
	}
	for i := 0; i < len(sku); i++ {
		c := sku[i]
		isLetter := (c >= 'A' && c <= 'Z') || (c >= 'a' && c <= 'z')
		isDigit := c >= '0' && c <= '9'
		if !isLetter && !isDigit && c != '.' && c != '_' && c != '-' {
			return false
		}
	}
	return true
}

func isValidOrderID(id string) bool {
	return len(id) >= 5 && len(id) <= 64 && strings.HasPrefix(id, "ord-") && isValidSKU(id[4:])
}

func newMux(notificationsURL string, client *http.Client) *http.ServeMux {
	return newMuxWithStore(notificationsURL, client, newOrderStore(maxStoredOrders))
}

func newMuxWithStore(notificationsURL string, client *http.Client, store *orderStore) *http.ServeMux {
	target := strings.TrimRight(notificationsURL, "/")
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"service":    "checkout-api",
			"status":     "ok",
			"recordedAt": time.Now().UTC().Format(time.RFC3339),
		})
	})

	mux.HandleFunc("GET /orders/{id}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		if !isValidOrderID(id) {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_order_id"})
			return
		}
		ord, ok := store.get(id)
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]string{"error": "order_not_found"})
			return
		}
		writeJSON(w, http.StatusOK, ord)
	})

	mux.HandleFunc("POST /v1/checkout/orders", func(w http.ResponseWriter, r *http.Request) {
		var req orderRequest
		if err := json.NewDecoder(http.MaxBytesReader(w, r.Body, 4096)).Decode(&req); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_order"})
			return
		}
		if !isValidSKU(req.SKU) || req.Quantity < 1 || req.Quantity > 10 {
			writeJSON(w, http.StatusBadRequest, map[string]string{"error": "invalid_order"})
			return
		}
		now := time.Now().UTC()
		orderID := "ord-" + uuid.NewString()
		payload, _ := json.Marshal(map[string]any{
			"orderId": orderID,
			"sku":     req.SKU,
		})
		resp, err := client.Post(target+"/v1/notifications/dispatch", "application/json", bytes.NewReader(payload))
		if err != nil || resp.StatusCode >= 300 {
			if resp != nil {
				_ = resp.Body.Close()
			}
			writeJSON(w, http.StatusBadGateway, map[string]any{
				"service":    "checkout-api",
				"upstream":   "degraded",
				"recordedAt": now.Format(time.RFC3339),
			})
			return
		}
		_ = resp.Body.Close()

		recordedAt := now.Format(time.RFC3339)
		store.put(storedOrder{
			OrderID:    orderID,
			SKU:        req.SKU,
			Quantity:   req.Quantity,
			OrderDate:  now.Format("2006-01-02"),
			Status:     "completed",
			RecordedAt: recordedAt,
		})
		writeJSON(w, http.StatusAccepted, map[string]any{
			"orderId":    orderID,
			"recordedAt": recordedAt,
		})
	})

	return mux
}

func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}

func main() {
	port := os.Getenv("PORT")
	if port == "" {
		port = "8081"
	}
	metricsPort := os.Getenv("METRICS_PORT")
	if metricsPort == "" {
		metricsPort = "9081"
	}
	notificationsURL := os.Getenv("NOTIFICATIONS_API_URL")
	if notificationsURL == "" {
		notificationsURL = "http://notifications-api.shop-live.svc.cluster.local:8082"
	}
	metrics := newMetricsRegistry("checkout-api", os.Getenv("RELEASE"))
	metricsSrv := &http.Server{
		Addr:              ":" + metricsPort,
		Handler:           newMetricsMux(metrics),
		ReadHeaderTimeout: 5 * time.Second,
	}
	go func() {
		log.Printf("checkout-api metrics listening on :%s", metricsPort)
		if err := metricsSrv.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("metrics server failed: %v", err)
		}
	}()
	srv := &http.Server{
		Addr:              ":" + port,
		Handler:           metrics.wrap(newMux(notificationsURL, &http.Client{Timeout: 2 * time.Second})),
		ReadHeaderTimeout: 5 * time.Second,
	}
	log.Printf("checkout-api listening on :%s", port)
	log.Fatal(srv.ListenAndServe())
}
