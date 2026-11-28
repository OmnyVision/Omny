# Build context: the parent Omny/ directory.
#   docker build -f omny-agent/Dockerfile -t omny-agent .
FROM golang:1.26-alpine AS build
RUN apk add --no-cache build-base
WORKDIR /src
COPY omny-agent/ ./omny-agent/
COPY omny-pkg/ ./omny-pkg/
WORKDIR /src/omny-agent
RUN CGO_ENABLED=1 go build -tags "netgo osusergo sqlite_omit_load_extension" -ldflags="-linkmode external -extldflags -static" -o /omny-agent ./cmd/omny-agent

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-agent /omny-agent
ENTRYPOINT ["/omny-agent"]
