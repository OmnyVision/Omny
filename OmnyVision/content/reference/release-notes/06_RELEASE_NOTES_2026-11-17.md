# Omny — Доделка задач, корреляция событий, time periods, suppression

**Дата:** 2026-11-17
**Номер:** 06

Закрытие пробелов ревью (полнота функционала) и снижение шума алертинга:
корреляция событий, периоды времени и расширенный suppression.

---

## 1. Конфигурация (task 01)

- `Base` (Logging/TLS) реально встроен в `Server` и `Proxy` (`yaml:",inline"`).
- `Gateway`/`Webservice` `Validate()` переведены на накопление всех ошибок (`Validation`).
- `omny-server` переведён на паттерн `run() error` — при сбое инициализации уже
  открытые ресурсы (DB/NATS) закрываются через `defer`.
- Тесты: `Base` embedding, multi-error validation (server/gateway/webservice).

## 2. Item types (task 03)

- HTTP: использует `item.Timeout`/`item.Retries` (повтор только retryable-ошибок).
- Dependent: детект циклов + лимит глубины (16).
- Calculated: лимит токенов (256) и вызовов `last()` (64).
- SNMP: тесты хелперов (version/auth/priv/value).
- Capability matrix в `docs_monitoring.md`.

## 3. Производительность БД (task 04)

- Метрики гипертаблиц: `omny_hypertable_size_bytes/chunks/compressed_chunks`.
- Латентность запросов расширена на `ListHosts/ListItems/ListItemsWithState/QueryTrends/ListProblems`.
- Бенчмарк `monitoring.Compute` (50k элементов).
- Prometheus dashboard (`observability/prometheus/dashboard-db.json`).

## 4. Retention (task 05)

- `downsample_enabled` теперь реально управляет downsampling.
- Downsampling для unsigned (`trends_daily_uint`/`trends_weekly_uint`, миграция `00018`).
- Метрики retention per-policy (`omny_retention_items_deleted{policy=...}`).

## 5. Alerting (task 06)

- Recovery-флаги `ack_problem`/`close_problem`/`set_severity` применяются.
- `EscalationStep.Severity` переопределяет severity проблемы.
- Эскалация: retry с экспоненциальным backoff + лимит попыток.
- Webhook: SSRF-защита (запрет loopback/private/link-local/multicast).
- Script sender: allowlist.
- Тесты: SSRF + script allowlist.

---

## 6. Корреляция событий

- `internal/alerting/correlation.go` — `CorrelationEngine.Correlate`.
- Правила (`/correlations`): `group_by` (`tag`/`host`/`trigger`), `group_key`, `action`
  (`link`/`suppress`).
- Вторичные события не создают отдельных уведомлений; при `link` связываются с root
  (таблица `event_correlation_links`), при `suppress` — подавляются.
- Состояние root-проблемы хранится в `correlation_state` (активный root по ключу).
- API: `GET /events/{id}/correlations` — связанные события.

## 7. Периоды времени (time periods)

- `internal/alerting/timeperiod.go` — `TimePeriodIsActive` (день недели + интервал,
  поддержка пересечения полуночи).
- Окно обслуживания (`timeperiodid`) подавляет уведомления только в активные часы.
- API: `GET/POST /timeperiods`, `GET/PUT/DELETE /timeperiods/{id}`.

## 8. Расширенный suppression

- Условия по `item_id`/`host_id`/`trigger_id`/`tag_key`/`tag_value` + срок `active_until`.
- API: `GET/POST /suppressions`, `GET/PUT/DELETE /suppressions/{id}`.

## 9. UI

- Страницы Correlations и Time periods.

---

## Проверка

```bash
cd OmnyServer && go build ./... && go vet ./... && go test ./...
cd OmnyFrontend && npm run build && npm run lint && npm test
```

Развёрнуто на vm-1: миграции `00016`–`00019` применены, `/readyz` → 200, CRUD
корреляций/периодов/suppression проверен через API.
