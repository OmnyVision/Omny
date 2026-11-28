# Настройка OmnyServer (ядро)

## Локально (демо)

Конфигурация `omny-server.yaml` (секреты через переменные окружения):

```yaml
listen: ":8080"          # REST API
grpc_listen: ":9090"     # gRPC (proxy/gateway)
trapper_listen: ":10051" # активные агенты
db:
  dsn: "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@localhost:5432/${POSTGRES_DB}?sslmode=disable"
nats:
  url: "nats://localhost:4222"
  stream: "omny"
jwt_secret: "${JWT_SECRET}"
workers:
  pollers: 10
  preprocessors: 5
  triggers: 5
  alerters: 2
logging:
  level: "info"
  format: "text"

# Масштабирование/HA (опционально)
role: "all"                 # api | worker | all
deployment_profile: "standard"  # single | standard | large
worker_id: 0                # 0-based shard index
worker_count: 3             # total worker shards
```

В Compose `POSTGRES_PASSWORD` и `JWT_SECRET` обязательны и проверяются до запуска. Сам бинарник технически допускает запуск без DSN, но без PostgreSQL не будет полноценной persistence и production-работы; для production PostgreSQL, JWT secret и NATS должны быть настроены.

Запуск:

```bash
cd Omny/OmnyServer
go build -o omny-server ./cmd/omny-server
./omny-server -config omny-server.yaml
```

Проверка: `curl http://localhost:8080/healthz` → `{"status":"ok"}`.

Health/readiness:

- `GET /healthz` — liveness (процесс жив);
- `GET /readyz` — readiness: проверяет готовность зависимостей — PostgreSQL (`pgxpool.Ping`), NATS (`Conn.Status == CONNECTED`) и gRPC listener (TCP-диал). Возвращает 503, пока зависимости не готовы.

**Bootstrap пользователя** (первый запуск, без токена):

```bash
curl -X POST http://localhost:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"REPLACE_WITH_YOUR_PASSWORD","role":"admin"}'
```

Далее логин: `POST /api/v1/auth/login` → JWT.

## На сервере (production)

- `jwt_secret` — длинный случайный секрет (не в git, через env/secret-manager).
- `db.dsn` — отдельный пользователь БД с минимальными правами.
- **TLS/PSK/mTLS** — реализованы: `tls` (mTLS для gRPC), `agent_tls` (PSK/cert для агентов), `profile: production` отклоняет `unencrypted`. Секреты — через `psk_file`/`psk_env`.
- **Масштабирование/HA** — `role` (api|worker|all), `worker_id`/`worker_count` (шардирование + leases с rebalancing), `deployment_profile`.
- `nats.url` — адрес доступного NATS; поддерживает список адресов через запятую (cluster).
- Helm — минимальный chart для server/frontend и инфраструктуры, не эквивалент полного Compose-стека.
- Включить `/metrics` для Prometheus; production OpenTelemetry backend требует отдельной настройки.

## Порядок инициализации (startup order)

```text
config → logging → store (DB) → bus (NATS) → cache → workers → listeners
```

Каждый этап возвращает ошибку с контекстом; при сбое уже инициализированные компоненты завершаются корректно (graceful shutdown). Настройки секретов — только через `${VAR}`/env, не в YAML.

```bash
docker build -f OmnyServer/Dockerfile -t omny-server .
docker run -d -p 8080:8080 -p 9090:9090 -p 10051:10051 \
  -e OMNY_CONFIG=/etc/omny/omny-server.yaml \
  -v /etc/omny/omny-server.yaml:/etc/omny/omny-server.yaml:ro \
  omny-server
```
