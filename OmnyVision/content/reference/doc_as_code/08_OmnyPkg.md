# OmnyPkg — структура кода

Модуль: `omny.dev/pkg`. Общие пакеты.

## Каталоги

```
OmnyPkg/
├── api/
│   └── errors.go                # модель ошибок API (+ rate_limited)
├── config/
│   ├── config.go                # Server/Agent/Proxy + TLS/PSK/Logging/DB/NATS/Workers + role/profile
│   └── loader.go                # Base, Loader, Validation, Validator
├── health/
│   └── health.go                # Checker, Registry, /healthz + /readyz
├── protocol/
│   ├── agent.go                 # протокол агентов Zabbix
│   └── tls.go                   # TLS/PSK helpers (ServerTLSConfig/ClientTLSConfig)
└── zabbix/
    ├── xml.go                   # парсер XML-экспорта Zabbix
    ├── mapping.go               # ItemType/ValueType/Priority/PreprocessingType
    └── ir.go                    # IR + UnsupportedFeature + CompatibilityReport + BuildIR
```

## Ключевые типы

- **protocol**: `PassiveRequest/Response`, `ActiveChecksRequest/Response`, `AgentDataRequest`, `SenderDataRequest`, `InfoResponse`, `IsJSON`, `IsNotSupported`, `ParseRequestType`; `PSK`, `Cert`, `ServerTLSConfig`, `ClientTLSConfig`, `ResolveSecret`, `LoadPSK`.
- **config**: `Server` (role, deployment_profile, worker_id/worker_count, agent_tls, rate_limit), `Agent`, `Proxy`, `TLS`, `PSK`, `Logging`, `DB`, `NATS`, `Workers`, `Spool`; `Base` (+`IsProduction`), `Loader` (YAML + env), `Validation`, `Validator`; `Server.IsAPI/IsWorker/ApplyDeploymentProfile`.
- **health**: `Checker`, `Registry`, `NewCheck`, `HealthHandler`/`ReadyHandler`/`Handler`.
- **api**: `ErrorResponse`, коды ошибок (включая `rate_limited`).
- **zabbix**: `Export`, `Parse`, `BuildIR`, `IR`, `CompatibilityReport`, `UnsupportedFeature`, `ItemType`/`ValueType`/`Priority`/`PreprocessingType`.
