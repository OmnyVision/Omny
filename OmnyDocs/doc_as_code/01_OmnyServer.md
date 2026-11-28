# OmnyServer — структура кода

Модуль: `omny.dev/server`. Ядро системы.

## Каталоги

```
OmnyServer/
├── cmd/omny-server/main.go      # точка входа, сборка всех компонентов
├── internal/
│   ├── api/                     # REST API (chi)
│   │   ├── server.go            # роутер, middleware
│   │   ├── handlers.go          # hosts/items/history/trends
│   │   ├── handlers_triggers.go # triggers/problems/events
│   │   ├── handlers_discovery.go# templates/autoreg/discovery
│   │   ├── handlers_visualization.go # dashboards/services
│   │   ├── handlers_auth.go     # users/auditlog
│   │   ├── handlers_monitoring.go # /monitoring/summary
│   │   ├── handlers_alerting.go # actions/mediatypes/alerts/maintenance/...
│   │   ├── handlers_templates.go # effective config, versions, macros, links
│   │   ├── handlers_import.go   # XML-импорт шаблонов (validate/import/compatibility)
│   │   ├── middleware.go        # rate limit (token bucket) + body limit
│   │   └── auth.go              # JWT login, RBAC middleware, audit
│   ├── alerting/                # сопоставление событий, suppression, correlation, timeperiod
│   ├── alerter/                 # фоновый цикл доставки + движок эскалаций (escalation.go)
│   ├── auth/                    # JWT manager, bcrypt
│   ├── bus/                     # NATS JetStream + core broadcast (config sync, fan-out)
│   ├── cache/                   # in-memory config cache
│   ├── config/                  # YAML-конфигурация (shared.Loader)
│   ├── discovery/               # сетевое обнаружение, авторегистрация, iprange
│   ├── grpcapi/                 # gRPC ProxyService
│   ├── history/                 # пакетная запись с подтверждением commit и дисковый журнал poller
│   ├── lld/                     # low-level discovery (макросы, фильтры, overrides, движок)
│   ├── housekeeper/             # очистка устаревших данных
│   ├── logging/                 # zerolog
│   ├── metrics/                 # Prometheus-метрики (пул БД, латентность запросов)
│   ├── model/                   # доменные типы
│   ├── monitoring/              # freshness/availability, fleet summary
│   ├── notification/            # медиа-типы (webhook/smtp/script), макросы
│   ├── poller/                  # опрос (agent/simple/internal/http/calculated/aggregate/dependent)
│   ├── retention/               # резолвинг политик хранения (item > group > global)
│   ├── preproc/                 # предобработка значений (jsonpath/xml/delta/js/prometheus/throttling/validation/fallback)
│   ├── scheduler/               # планировщик опросов
│   ├── store/                   # PostgreSQL (pgx) + миграции
│   │   ├── postgres.go          # подключение, миграции
│   │   ├── hosts.go, items.go   # CRUD
│   │   ├── history.go, trends.go
│   │   ├── triggers.go, problems.go
│   │   ├── templates.go, template_versions.go, discovery.go
│   │   ├── monitoring.go, alerting.go
│   │   ├── visualization.go, auth.go, housekeeping.go
│   │   ├── import.go            # транзакционный импорт шаблонов (XML)
│   │   ├── leases.go            # worker_leases (fencing tokens)
│   │   ├── advisory.go          # advisory locks (идемпотентность)
│   │   └── migrations/          # SQL up/down (00001..00025)
│   ├── template/                # наследование шаблонов, макросы, effective config
│   ├── trapper/                 # приём активных данных (10051)
│   ├── trends/                  # агрегация трендов (часовая + daily/weekly downsampling)
│   ├── trigger/                 # парсер/вычислитель выражений, engine
│   ├── worker/                   # лизинг worker'а + динамическое шардирование (Manager)
│   └── ws/                      # WebSocket hub (Broadcast + BroadcastRaw)
├── openapi.yaml                 # OpenAPI-спецификация
└── Dockerfile
```

## Ключевые потоки

1. **Сбор**: scheduler → poller (agent/simple/internal) → history writer.
2. **Приём**: trapper (10051) → history writer.
3. **Запись**: history writer → store.InsertHistory (пакетно) + upsert `item_state`.
4. **Триггеры**: history writer onFlush → trigger engine → проблемы/события → WS/NATS.
5. **Алертинг**: trigger engine onProblem → alerting (maintenance/suppression/action match) → alerts → alerter (доставка через media types).
6. **API**: chi-роутер → store → JSON.
7. **HA**: роли `api|worker|all`; worker sharding по активным лизингам (rebalancing при failover); config sync (`config.reload`) и event fan-out (`problems`/`events`) через NATS broadcast.

## Health/readiness

`/healthz` (liveness) и `/readyz` (readiness) через `omny.dev/pkg/health`. Readiness проверяет PostgreSQL (`pgxpool.Ping`), NATS (`Conn.Status`) и gRPC listener (TCP-диал).

## Миграции

| Версия | Содержание |
|--------|-----------|
| 00001 | hosts, items, groups, interface, applications, templates, history*/trends* |
| 00002 | triggers, functions, events, problem |
| 00003 | template_links, autoreg_host, discovery_rule, dchecks, dhosts, lld_rule, item_discovery |
| 00004 | timestamps для templates |
| 00005 | dashboards, widget, services, services_links, service_problem |
| 00006 | users, auditlog |
| 00007 | retention-политики TimescaleDB |
| 00008 | item_state (freshness/availability) |
| 00009 | alerting-таблицы (media_types, actions, alerts, maintenance, …) |
| 00010 | subject/message в alerts |
| 00011 | template_versions, template_macros |
| 00012 | item collectors: headers, auth_ref, timeout, retries, proxy_id, security_profile_id |
| 00013 | TimescaleDB compression + индексы (problem/events/auditlog) |
| 00014 | retention_policies, retention_bindings, trends_daily, trends_weekly |
| 00015 | alerting: escalation_id, escalation_step, op_type/send_to/recovery, escalation step fields |
| 00016 | templateid на triggers |
| 00017 | items.hostid nullable (template items) |
| 00018 | trends_daily_uint, trends_weekly_uint (downsampling unsigned) |
| 00019 | correlation columns + correlation_state + event_correlation_links + suppression fields |
| 00020 | LLD: item/trigger prototypes, lld_filters, lld_overrides, discovered_objects, lld_runs, grace_period |
| 00021 | lld_rule timestamps |
| 00022 | preprocessing_state (stateful-шаги предобработки) |
| 00023 | идемпотентность: unique-индексы trends/alerts.dedupe_key |
| 00024 | template_import_reports (отчёты XML-импорта) |
| 00025 | worker_leases (fencing tokens для шардирования) |
