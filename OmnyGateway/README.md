# OmnyGateway

Шлюзы протоколов: JMX и SNMP traps. Модуль: `omny.dev/gateway`.

## Реализовано

- **gRPC `GatewayService`** (`CollectJMX`) — JMX-чтение через Jolokia (JMX-over-HTTP).
- **SNMP trap receiver** — приём трапов по UDP (gosnmp), парсинг переменных.
- Конфигурация YAML (`grpc_listen`, `snmptrap_listen`), graceful shutdown.

## Запуск

```bash
go build -o omny-gateway ./cmd/omny-gateway
./omny-gateway -config /path/to/gateway.yaml
```

Пример конфигурации:

```yaml
grpc_listen: ":9091"
snmptrap_listen: ":162"   # порт 162 требует прав root
```

## Проверка

```bash
gofmt -l . && go vet ./... && go test ./...
```

## Что дальше

Маппинг SNMP-трапов на элементы, TLS/mTLS для gRPC, метрики, поддержка
аутентификации SNMPv3 в trap receiver.

Статус: ядро реализовано. Задача: `../OmnyDocs/task/9.task_OmnyGateway.md`
