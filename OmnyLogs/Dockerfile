FROM golang:1.26 AS build
WORKDIR /src
COPY OmnyProto/ OmnyProto/
COPY OmnyPkg/ OmnyPkg/
COPY OmnyLogs/ OmnyLogs/
WORKDIR /src/OmnyLogs
RUN CGO_ENABLED=0 go build -mod=readonly -o /omny-logs ./cmd/omny-logs && CGO_ENABLED=0 go build -mod=readonly -o /omny-logs-transfer ./cmd/omny-logs-transfer

FROM alpine:3.20
COPY --from=build /omny-logs /omny-logs
COPY --from=build /omny-logs-transfer /omny-logs-transfer
USER 65534:65534
ENTRYPOINT ["/omny-logs"]
