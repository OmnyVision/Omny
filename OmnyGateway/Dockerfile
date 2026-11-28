# Build context: the parent Omny/ directory.
#   docker build -f OmnyGateway/Dockerfile -t omny-gateway .
FROM golang:1.26 AS build
WORKDIR /src
COPY OmnyGateway/ ./OmnyGateway/
COPY OmnyPkg/ ./OmnyPkg/
COPY OmnyProto/ ./OmnyProto/
WORKDIR /src/OmnyGateway
RUN CGO_ENABLED=0 go build -o /omny-gateway ./cmd/omny-gateway

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-gateway /omny-gateway
ENTRYPOINT ["/omny-gateway"]
