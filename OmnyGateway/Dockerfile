# Build context: the parent Omny/ directory.
#   docker build -f omny-gateway/Dockerfile -t omny-gateway .
FROM golang:1.26 AS build
WORKDIR /src
COPY omny-gateway/ ./omny-gateway/
COPY omny-pkg/ ./omny-pkg/
COPY omny-proto/ ./omny-proto/
WORKDIR /src/omny-gateway
RUN CGO_ENABLED=0 go build -o /omny-gateway ./cmd/omny-gateway

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-gateway /omny-gateway
ENTRYPOINT ["/omny-gateway"]
