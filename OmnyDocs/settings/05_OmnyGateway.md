# Настройка OmnyGateway

Шлюзы JMX (Java-приложения) и SNMP traps.

## Локально (демо)

Конфигурация `omny-gateway.yaml`:

```yaml
grpc_listen: ":9091"       # gRPC GatewayService
snmptrap_listen: ":10162"  # SNMP traps (162 требует root)
health_listen: ":9092"     # HTTP health/readiness
```

Запуск:

```bash
cd Omny/OmnyGateway
go build -o omny-gateway ./cmd/omny-gateway
./omny-gateway -config omny-gateway.yaml
```

## На сервере (production)

- `grpc_listen` — адрес для `omny-server`; mTLS через `tls.mode: cert` (cert/key/ca).
- `snmptrap_listen` — порт 162 (нужны права root или `setcap`).
- `health_listen` — HTTP health/readiness: `/healthz` (liveness) и `/readyz` (readiness, проверяет gRPC listener и приёмник SNMP-трапов).
- JMX-чтение через Jolokia (JMX-over-HTTP) на целевых Java-приложениях.

```bash
docker build -f OmnyGateway/Dockerfile -t omny-gateway .
docker run -d -p 9091:9091 -p 162:162/udp \
  -v /etc/omny/omny-gateway.yaml:/etc/omny/omny-gateway.yaml:ro \
  omny-gateway -config /etc/omny/omny-gateway.yaml
```
