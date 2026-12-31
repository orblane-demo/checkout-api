FROM golang:1.27@sha256:3e9fdd830830e9c6005d172aefd8a14aa1fd193c9975c6cb244b7810173f6d1a AS build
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
