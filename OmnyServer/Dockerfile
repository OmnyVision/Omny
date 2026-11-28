# Build context: the parent Omny/ directory (monorepo with replace directives).
#   docker build -f omny-server/Dockerfile -t omny-server .
FROM golang:1.26 AS build
WORKDIR /src
COPY omny-server/ ./omny-server/
COPY omny-pkg/ ./omny-pkg/
COPY omny-proto/ ./omny-proto/
WORKDIR /src/omny-server
RUN CGO_ENABLED=0 go build -o /omny-server ./cmd/omny-server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-server /omny-server
ENTRYPOINT ["/omny-server"]
