# Build context: the parent Omny/ directory.
#   docker build -f omny-proxy/Dockerfile -t omny-proxy .
FROM golang:1.26 AS build
WORKDIR /src
COPY omny-proxy/ ./omny-proxy/
COPY omny-pkg/ ./omny-pkg/
COPY omny-proto/ ./omny-proto/
WORKDIR /src/omny-proxy
RUN CGO_ENABLED=0 go build -o /omny-proxy ./cmd/omny-proxy && CGO_ENABLED=0 go build -o /omny-spool-migrate ./cmd/omny-spool-migrate

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-proxy /omny-proxy
COPY --from=build /omny-spool-migrate /omny-spool-migrate
ENTRYPOINT ["/omny-proxy"]
