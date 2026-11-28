# OmnyWebservice — структура кода

Модуль: `omny.dev/webservice`. Отчёты и интеграции.

## Каталоги

```
OmnyWebservice/
├── cmd/omny-webservice/main.go  # точка входа
├── internal/
│   ├── api/                     # HTTP API (/healthz, /readyz, /reports/hosts)
│   ├── config/                  # YAML-конфигурация
│   ├── integration/            # webhook (Slack/Telegram/PagerDuty)
│   └── report/                  # PDF-генерация (gofpdf)
└── Dockerfile
```

## Ключевые компоненты

- **report.Generate** — PDF-отчёт по хостам.
- **integration.Webhook** — отправка JSON на webhook-URL.
- **api.Server** — HTTP-обработчики, fetch хостов из OmnyServer.
- **Health** — `/healthz` (liveness) и `/readyz` (readiness: доступность omny-server через `/healthz`).
