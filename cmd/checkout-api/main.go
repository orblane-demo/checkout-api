package main

import (
	"bytes"
	"encoding/json"
	"log"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/google/uuid"
)

type orderRequest struct {
	SKU      string `json:"sku"`
	Quantity int    `json:"quantity"`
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

func newMux(notificationsURL string, client *http.Client) *http.ServeMux {
	target := strings.TrimRight(notificationsURL, "/")
	mux := http.NewServeMux()

	mux.HandleFunc("GET /healthz", func(w http.ResponseWriter, _ *http.Request) {
		writeJSON(w, http.StatusOK, map[string]any{
			"service":    "checkout-api",
			"status":     "ok",
			"recordedAt": time.Now().UTC().Format(time.RFC3339),
		})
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
				"recordedAt": time.Now().UTC().Format(time.RFC3339),
			})
			return
		}
		_ = resp.Body.Close()
		writeJSON(w, http.StatusAccepted, map[string]any{
			"orderId":    orderID,
			"recordedAt": time.Now().UTC().Format(time.RFC3339),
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
