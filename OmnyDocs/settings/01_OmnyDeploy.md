# Настройка OmnyDeploy (инфраструктура)

Поднимает PostgreSQL + TimescaleDB, NATS JetStream и приложения Omny через Compose.

## Локально (демо)

```bash
# Из корня репозитория
cd OmnyDeploy
cp .env.example .env
# Отредактируйте .env: обязательны POSTGRES_PASSWORD и JWT_SECRET.
docker compose up -d --build
docker compose ps
```

Проверка:

```bash
docker compose exec postgres psql -U omny -d omny -c "SELECT extname FROM pg_extension;"
# должен быть timescaledb
```

Минимальные параметры `.env` для demo (не используйте эти значения в production):

```
POSTGRES_USER=omny
POSTGRES_PASSWORD=<strong-password>
POSTGRES_DB=omny
POSTGRES_PORT=5432
NATS_CLIENT_PORT=4222
NATS_MONITOR_PORT=8222
JWT_SECRET=<random-secret>
FRONTEND_PORT=808
```

Файл `.env.example` содержит только placeholders и может быть скопирован в `.env`. Реальные secrets не должны попадать в git.

## На сервере (production)

- Основной поддерживаемый путь — `docker-compose.prod.yml`; Helm-чарт — минимальный рабочий chart только для PostgreSQL, NATS, server и frontend.
- Обязательно сменить пароль БД, JWT secret и ограничить доступ (firewall/VPC).
- [Парная физическая копия и восстановление](../../OmnyDeploy/backup/logs-cutover.md#репетиция-физического-восстановления) выполняются через `backup/logs_pair.py` в отдельном проекте Compose. Для восстановления укажите последним `docker-compose.restore.yml`, запустите только две PostgreSQL и сверьте данные. Для обычного обновления сохраняйте исходный project name и тома. Срок хранения, шифрование и WAL/PITR настраиваются отдельно.
- **TLS/PSK/mTLS** — реализованы (см. `docs_server.md` §6.2, `docs_agent.md` §4.1); включение через `tls`/`agent_tls` + `profile: production`.
- **Масштабирование/HA** — реализованы роли `api|worker|all`, worker sharding + leases (rebalancing), config sync и event fan-out через NATS (см. `docs_server.md` §8).
- NATS JetStream — в Compose одна инсталляция; `nats.url` поддерживает список адресов через запятую (cluster), но готовый 3-нодный кластер в deploy не описан.

```bash
cd OmnyDeploy
umask 077
config=$(mktemp "$HOME/omny-values.XXXXXXXX")
printf 'postgres:\n  password: "%s"\nserver:\n  jwtSecret: "%s"\n' \
  "$(openssl rand -hex 24)" "$(openssl rand -hex 32)" > "$config"
helm install omny ./helm/omny -f "$config"
```

Перед обновлением и переустановкой изучите [порядок сохранения основной БД](../../OmnyDeploy/helm/omny/postgres.md). Сохраните исходные секреты для повторного подключения.

## Добавление сервисов

Для полного стека используйте один из актуальных Compose-файлов:

```bash
docker compose -f docker-compose.yml up -d --build
# или production images:
docker compose -f docker-compose.prod.yml up -d
```

Отдельные `compose/*.yml` не являются поддерживаемым способом запуска и не должны использоваться как источник актуальной конфигурации.
