# Build context: the parent Omny/ directory (monorepo with replace directives).
#   docker build -f OmnyServer/Dockerfile -t omny-server .
FROM golang:1.26 AS build
WORKDIR /src
COPY OmnyServer/ ./OmnyServer/
COPY OmnyPkg/ ./OmnyPkg/
COPY OmnyProto/ ./OmnyProto/
WORKDIR /src/OmnyServer
RUN CGO_ENABLED=0 go build -o /omny-server ./cmd/omny-server

FROM alpine:3.20
RUN apk add --no-cache ca-certificates
COPY --from=build /omny-server /omny-server
ENTRYPOINT ["/omny-server"]
