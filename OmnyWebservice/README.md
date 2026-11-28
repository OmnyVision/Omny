# OmnyWebservice

Отчёты и внешние интеграции. Модуль: `omny.dev/webservice`.

## Реализовано

- **PDF-отчёты** (`/reports/hosts`) — генерация через gofpdf, данные из API сервера.
- **Webhook-интеграции** — Slack, Telegram, PagerDuty (Events API v2), универсальный sender.
- HTTP API: `/healthz`, `/reports/hosts`.
- Конфигурация YAML (`listen`, `server_url`), graceful shutdown.

## Запуск

```bash
go build -o omny-webservice ./cmd/omny-webservice
./omny-webservice -config /path/to/webservice.yaml
```

Пример конфигурации:

```yaml
listen: ":8081"
server_url: "http://localhost:8080"
```

## Проверка

```bash
gofmt -l . && go vet ./... && go test ./...
```

## Что дальше

Отчёты SLA по IT-сервисам, отправка уведомлений по медиа-типам из действий,
подключение webhook-интеграций к alerter'у сервера.

Статус: ядро реализовано. Задача: `../OmnyDocs/task/10.task_OmnyWebservice.md`
