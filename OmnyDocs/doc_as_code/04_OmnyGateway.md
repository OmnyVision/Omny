# OmnyGateway — структура кода

Модуль: `omny.dev/gateway`. Шлюзы JMX и SNMP traps.

## Каталоги

```
OmnyGateway/
├── cmd/omny-gateway/main.go     # точка входа
├── internal/
│   ├── config/                  # YAML-конфигурация
│   ├── grpcapi/                 # GatewayService (CollectJMX)
│   ├── jmx/                     # JMX-бэкенд (Jolokia)
│   ├── snmp/                    # SNMP polling (GET/WALK/BULK, v1/v2c/v3)
│   └── snmptrap/                # SNMP trap receiver (gosnmp)
└── Dockerfile
```

## Ключевые компоненты

- **Jolokia** — JMX-over-HTTP бэкенд (`Collect`).
- **GatewayServer** — gRPC `CollectJMX` + `CollectSNMP`.
- **snmp.Poller** — SNMP polling через gosnmp (get/walk/bulk, v1/v2c/v3 с USM).
- **Receiver** — SNMP trap listener (UDP), парсинг переменных, `Running()`.
- **Forwarder** — постановка в bbolt, отправка и обработка ACK в `internal/snmptrap/forward.go`. Проверка получателя, просмотр и одноразовое принятие старого остатка находятся в `internal/snmptrap/recipient.go`.
- **Health** — `/healthz` (liveness) и `/readyz` (readiness: gRPC listener + SNMP trap receiver) на `health_listen` (по умолчанию `:9092`).
