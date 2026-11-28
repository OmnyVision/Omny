# Настройка OmnyWebservice

Отчёты (PDF) и внешние интеграции (Slack/Telegram/PagerDuty).

## Локально (демо)

Конфигурация `omny-webservice.yaml`:

```yaml
listen: ":8081"
server_url: "http://localhost:8080"  # omny-server API
```

Запуск:

```bash
cd Omny/OmnyWebservice
go build -o omny-webservice ./cmd/omny-webservice
./omny-webservice -config omny-webservice.yaml
```

Проверка: `curl http://localhost:8081/healthz` → `{"status":"ok"}`.
Отчёт: `curl http://localhost:8081/reports/hosts` → PDF.

## На сервере (production)

- `server_url` — адрес `omny-server` во внутренней сети. Compose использует `http://omny-server:8080`; для внешнего доступа — TLS reverse proxy.
- Webhook-интеграции настраиваются через медиа-типы.

```bash
docker build -f OmnyWebservice/Dockerfile -t omny-webservice .
docker run -d -p 8081:8081 \
  -v /etc/omny/omny-webservice.yaml:/etc/omny/omny-webservice.yaml:ro \
  omny-webservice -config /etc/omny/omny-webservice.yaml
```
