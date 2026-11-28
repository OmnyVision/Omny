# OmnyProto — структура кода

Модуль: `omny.dev/proto`. gRPC-контракты.

## Каталоги

```
OmnyProto/
├── proxy.proto                  # ProxyService
├── gateway.proto                # GatewayService
├── proxy/v1/                    # сгенерированный Go-код (proxyv1)
├── gateway/v1/                  # сгенерированный Go-код (gatewayv1)
└── Makefile                     # регенерация
```

## Сервисы

- **ProxyService**: `GetConfig(ProxyConfigRequest) → ProxyConfig`, `SendData(stream ProxyData) → SendDataResponse`.
- **GatewayService**: `CollectJMX(JMXRequest) → JMXResponse`.

## Регенерация

```bash
go install google.golang.org/protobuf/cmd/protoc-gen-go@latest
go install google.golang.org/grpc/cmd/protoc-gen-go-grpc@latest
make gen
```
