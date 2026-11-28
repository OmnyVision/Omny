# OmnyProxy — структура кода

Модуль: `omny.dev/proxy`. Распределённый сбор.

## Каталоги

```
OmnyProxy/
├── cmd/omny-proxy/main.go       # точка входа
├── internal/
│   ├── config/                  # YAML-конфигурация
│   ├── model/                   # Entry, Value
│   ├── poller/                  # пассивный опрос агентов
│   ├── proxy/                   # оркестрация (flush/poll циклы)
│   ├── sender/                  # gRPC клиент (SendData/GetConfig)
│   ├── spool/                   # файловый буфер (at-least-once)
│   └── trapper/                 # приём активных данных
└── Dockerfile
```

## Ключевые компоненты

- **Spool** — newline-delimited файл, `Add`/`PeekAll`/`PeekValid`/`CommitAll`/`Writable`/`Bytes`/`OldestAge`, переживает рестарт; повреждённые сегменты изолируются (`PeekValid`).
- **Sender** — gRPC `ProxyService.SendData` (streaming) + `GetConfig`; mTLS через `tls.mode: cert`.
- **Trapper** — приём `agent data`/`sender data` → spool; отдаёт агентам active checks из конфигурации (`SetActiveChecks`).
- **Proxy** — flush-цикл (отправка + commit после ack), poll-цикл (по конфигурации); observability-метрики (`Status()`).
- **Config versioning** — стабильный `config_id` (хеш конфигурации); proxy перестраивает active checks только при расхождении.
- **Health/status** — `/healthz` (liveness), `/readyz` (readiness: записываемость спула), `/status` (JSON: `queue`/`spool_bytes`/`oldest_age_sec`/`send_failures`/`last_success`/`config_id`) на `health_listen` (по умолчанию `:10053`).
