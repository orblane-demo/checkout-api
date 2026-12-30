FROM golang:1.26@sha256:5ebd6e7dc13f9e273ed9470679eb295d8b6e7de3b6379c8a5e17a9e6c3eabd38 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/checkout-api ./cmd/checkout-api

FROM scratch
COPY --from=build /out/checkout-api /checkout-api
USER 65532:65532
ENV PORT=8081
EXPOSE 8081
ENTRYPOINT ["/checkout-api"]
