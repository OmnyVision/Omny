# Настройка OmnyProxy

Прокси для удалённых сетей: собирает данные локально, буферизует, передаёт на сервер.

## Локально (демо)

Конфигурация `omny-proxy.yaml`:

```yaml
mode: active                 # active | passive
server: "localhost:9090"     # gRPC omny-server
trapper_listen: ":10052"     # приём активных агентов прокси; server использует 10051
health_listen: ":10053"      # HTTP health/readiness
spool:
  path: "/tmp/omny-proxy-spool.dat"
  max_size_mb: 1024
  flush_interval: "5s"
```

Запуск:

```bash
cd Omny/OmnyProxy
go build -o omny-proxy ./cmd/omny-proxy
./omny-proxy -config omny-proxy.yaml
```

## На сервере (production)

- `server` — адрес gRPC `omny-server`; mTLS через `tls.mode: cert` (cert/key/ca).
- `spool.path` — постоянный том (переживает рестарт).
- `spool.max_size_mb` — общая квота спула. При приёме и импорте суммарный размер файлов спула ограничен одной третью квоты (около 341 МиБ при 1024 МиБ). Остаток зарезервирован для обработки подтверждений и записи отклонённых значений в пределах общей квоты.
- `health_listen` — HTTP health/readiness: `/healthz` (liveness), `/readyz` (readiness, проверяет записываемость спула), `/status` (JSON-метрики: `queue`/`spool_bytes`/`oldest_age_sec`/`send_failures`/`last_success`/`config_id`). Значение `last_success` — Unix-время последней обработанной квитанции с хотя бы одним `stored`. До первого такого подтверждения значение равно 0.
- Агенты в удалённой сети указывают прокси как `ServerActive`; прокси отдаёт им active checks из конфигурации.

```bash
docker build -f OmnyProxy/Dockerfile -t omny-proxy .
docker run -d -p 10052:10052 \
  -v /etc/omny/omny-proxy.yaml:/etc/omny/omny-proxy.yaml:ro \
  -v /var/lib/omny-proxy:/var/lib/omny-proxy \
  omny-proxy -config /etc/omny/omny-proxy.yaml
```
