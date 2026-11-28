# Issue 2: Бэклог развития

Общие отложенные задачи. Большая часть исходного бэклога уже закрыта; ниже — что
осталось и что сделано.

## Типы элементов данных

**Сделано:**
- HTTP agent (19), SNMP (1, через gateway), Calculated (15), Aggregate (16),
  Dependent (18) — с лимитами (глубина 16, токены 256).

**Не сделано:**
- SSH (22), Telnet (23), IPMI (20), Script (13), Browser (24), External (10).
- JMX — частично (есть gRPC `CollectJMX` в gateway, нет полноценного коллектора в poller).

## Предобработка

**Сделано (task_09, полный набор):**
- `multiplier`, `jsonpath`, `xml_xpath`, `trim`, `regex`, `delta`, `delta_per_second`,
  `javascript` (goja sandbox), `prometheus`, `throttling`, `validation`, `fallback`.
- Stateful-шаги — персистентное состояние в `preprocessing_state`.

**Не сделано:**
- `csv_to_json`, `xml_to_json`, `snmp_walk_to_json` — преобразователи сложных структур.

## Веб-сценарии и логи

**Не сделано:**
- Веб-сценарии (web monitoring): шаги, проверки кода/времени/содержимого, cookies/переменные.
- Лог-мониторинг: `log[...]`/`logrt[...]` на стороне агента, серверная обработка.

## Тренды в триггерах

**Не сделано:**
- Функции `trendavg`, `trendmin`, `trendmax` (по таблицам `trends*`).

## Безопасность / масштабирование / инфраструктура

**Сделано:**
- TLS/PSK/mTLS (task_10), secret management, rate limit, тонкий RBAC.
- `omny-migrate config/history/validate`.
- NATS JetStream (+ cluster через comma-separated URLs).
- Роли `api|worker|all`, worker sharding + leases, динамический rebalancing, config sync, fan-out.
- Идемпотентность (alerter `FOR UPDATE SKIP LOCKED` + `dedupe_key`, trends `ON CONFLICT`, advisory locks).
- JWT-аутентификация, OpenAPI, Docker-образы.

**Не сделано:**
- OpenTelemetry-трейсинг в приложениях (есть otel-collector в `observability/`, но нет distributed traces).
- HA/backup PostgreSQL (репликация, pgBackRest/WAL-G, проверенный restore drill).
- MySQL-источник в `omny-migrate` (сейчас только PostgreSQL).
- Перенос трендов в `omny-migrate` (сейчас только сырая история).
