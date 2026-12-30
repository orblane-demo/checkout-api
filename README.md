# checkout-api

Order checkout HTTP API for the Brightwave demo shop.
Validates incoming test orders on `POST /v1/checkout/orders`, generates a UUID order ID, and dispatches a notification to `notifications-api` with a 2-second timeout.

## Run locally

Start `notifications-api` on port `8082` first, then run:

```bash
NOTIFICATIONS_API_URL=http://127.0.0.1:8082 go run ./cmd/checkout-api
```

## Example

```bash
curl -sS -X POST http://127.0.0.1:8081/v1/checkout/orders \
  -H 'content-type: application/json' \
  -d '{"sku":"demo-widget-1","quantity":2}'
```

Returns HTTP `202` with JSON containing `orderId` and `recordedAt` once `notifications-api` accepts the dispatch.

## Metrics

Prometheus text metrics are served on a separate private port (`METRICS_PORT`, default `9081`) at `GET /metrics`.
It exports `shop_http_requests_total` (by fixed route pattern and status class), `shop_http_request_duration_seconds` histogram buckets, and `shop_build_info` (using `RELEASE`, default `dev`), with no raw paths or order identifiers.
