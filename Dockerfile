FROM golang:1.26@sha256:32e4116251cf38ec753a68834050bf4c973d3fd6678ffc02a0d932d1bcd4b0f3 AS build
WORKDIR /src
COPY go.mod go.sum ./
RUN go mod download
COPY cmd ./cmd
RUN CGO_ENABLED=0 GOOS=linux go build -trimpath -ldflags="-s -w" -o /out/checkout-api ./cmd/checkout-api

FROM scratch
ARG RELEASE=dev
COPY --from=build /out/checkout-api /checkout-api
USER 65532:65532
ENV PORT=8081
ENV METRICS_PORT=9081
ENV RELEASE=${RELEASE}
EXPOSE 8081
ENTRYPOINT ["/checkout-api"]
