# OmnyWebservice

Отчёты и внешние интеграции. Модуль: `omny.dev/webservice`.

## Реализовано

- **PDF-отчёты** (`/reports/hosts`) — генерация через gofpdf, данные из API сервера.
- **Webhook-интеграции** — Slack, Telegram, PagerDuty (Events API v2), универсальный sender.
- HTTP API: `/healthz`, `/readyz`, `/reports/hosts`.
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
report:
  allow_anonymous: false
  timeout: 30s
  max_hosts: 10000
  max_pages: 200
  max_bytes: 33554432
  max_pdf_pages: 2000
```

По умолчанию отчёт требует Bearer пользователя. Для установки с открытым API ядра можно явно включить `report.allow_anonymous`. Защищённое ядро продолжит проверять доступ. Параметры выборки, лимиты и статусы ответа описаны в [контракте отчёта](../OmnyDocs/api/services.md#omnywebservice--отчёт-по-хостам).

## Проверка

```bash
gofmt -l . && go vet ./... && go test ./...
```

## Что дальше

Отчёты SLA по IT-сервисам, отправка уведомлений по медиа-типам из действий,
подключение webhook-интеграций к alerter'у сервера.

Статус: ядро реализовано. Задача: `../OmnyDocs/task/10.task_OmnyWebservice.md`
