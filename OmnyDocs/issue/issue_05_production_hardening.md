# Issue 05: Production hardening (остаток)

Сервисы: **OmnyServer**, **OmnyDeploy**.

## Статус

Большая часть сделана. Осталось: распределённый трейсинг и HA/backup PostgreSQL.

## Реализовано

1. **TLS/mTLS** для gRPC (server↔proxy↔gateway) и PSK/cert для агентов.
2. **Rate-limit** на REST API (token bucket per-user/IP + body limit).
3. **Горизонтальное масштабирование** — роли `api|worker|all`, worker sharding +
   leases (fencing tokens), динамический rebalancing при failover, config sync и
   event fan-out через NATS, deployment profiles (`single`/`standard`/`large`).
4. **Идемпотентность** — alerter `FOR UPDATE SKIP LOCKED` + `dedupe_key`,
   trends `ON CONFLICT`, housekeeper/aggregator advisory locks.

## Не сделано

1. **OpenTelemetry-трейсинг** — распределённые трейсы по воркер-пулам.
   (`observability/otel-collector` есть, но приложения не эмитят трейсы.)
2. **HA/backup PostgreSQL** — репликация, pgBackRest/WAL-G, failover-сценарии,
   проверенный restore drill. (`OmnyDeploy/backup/` — только план.)
3. **NATS cluster из 3 нод** — сейчас одна инсталляция в Compose; поддержка
   comma-separated URLs есть, но готового 3-нодного кластера в deploy нет.

## Затрагивает

- `OmnyServer` — трейсинг (otel sdk), метрики.
- `OmnyDeploy/backup` — резервное копирование.
- `OmnyDeploy/docker-compose*.yml` / `helm` — NATS cluster, реплики, HA.

## Верификация (когда будет сделано)

Нагрузочный тест (100k items), failover реплики, трейсы в бэкенде, восстановление из бэкапа.
