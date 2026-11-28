# Omny — Alerting, Templates, Item types, БД, эскалации

**Дата:** 2026-11-16
**Номер:** 05

Крупный релиз: базовый алертинг (с эскалациями и recovery), шаблоны
(наследование/макросы/версии), новые типы элементов данных, оптимизация
PostgreSQL/TimescaleDB, единая конфигурация и health/readiness.

---

## 1. Алертинг (Фаза 1)

Реализован базовый контур уведомлений.

### Модель данных (миграции `00009`, `00010`)

Таблицы: `media_types`, `actions`, `action_conditions`, `action_operations`,
`user_media`, `alerts`, `alert_deliveries`, `timeperiods`, `maintenance_windows`,
`event_suppressions`, `event_correlations`, `escalations`, `escalation_steps`,
`notification_templates`, `event_tags`.

### Движок

- `internal/alerting` — сопоставление события с действиями (условия: severity, имя
  проблемы, имя хоста), создание `alerts` с dedupe-ключом и idempotency-ключом.
- `internal/alerter` — фоновый цикл доставки с экспоненциальным backoff (до 5 попыток)
  и логом `alert_deliveries`.
- `internal/notification` — медиа-типы: `webhook` (JSON POST), `smtp`, `script`
  (выключен по умолчанию); макросы `{TRIGGER.NAME}`, `{EVENT.ID}`.
- Maintenance-подавление (событие/проблема сохраняются, уведомления — нет) и
  suppression-правила (`severity_min`/`name_contains`/`host_contains`).

### API и UI

- REST: `/actions`, `/mediatypes`, `/alerts` (+`/retry`, `/deliveries`), `/timeperiods`,
  `/maintenance`, `/suppressions`, `/correlations`, `/escalations`,
  `/notification-templates`, `/user-media`.
- Frontend: страницы Actions, Media Types, Maintenance, Alerts.

---

## 2. Шаблоны (наследование, макросы, версии)

### Модель данных (миграция `00011`)

`template_versions` (version/status/config), `template_macros` (macro/value).
Наследование через существующую `template_links` (parent/child).

### Resolver (`internal/template`)

- DFS с защитой от циклов;
- детерминированный merge parent → child (child переопределяет parent);
- `EffectiveConfig`/`EffectiveMacros`/`EffectiveItems` с `origin` (источник значения);
- раскрытие макросов `{$NAME}` в `name` и `key` элемента.

### API и UI

- `GET /templates/{id}/effective`, `GET/POST /templates/{id}/versions`,
  `POST .../versions/{v}/publish|rollback`, `GET/POST /templates/{id}/macros`,
  `POST/DELETE /templates/{id}/links`.
- Frontend: страница Templates (список, effective config, макросы, версии, link parent).

---

## 3. Единая конфигурация и health/readiness

### OmnyPkg

- `config`: `Base`, `Loader` (YAML + env-подстановка `${VAR}`), `Validation`
  (накопление всех ошибок через `errors.Join`), `Validator`.
- `health`: `Checker`, `Registry`, `NewCheck`, обработчики `/healthz` + `/readyz`.

### Сервисы

- Все 5 сервисов используют общий `Loader`.
- `omny-server` `/readyz` проверяет PostgreSQL, NATS и gRPC listener.
- `omny-agent` `/readyz` (TCP-проверка порта `ListenPort`), `omny-proxy` `/readyz`
  (записываемость спула), `omny-gateway` `/readyz` (gRPC + SNMP trap), `omny-webservice`
  `/readyz` (доступность omny-server).
- Образы переведены на `alpine:3.20` + `ca-certificates` (поддержка in-container
  healthcheck `wget` и TLS для webhook/SMTP).

### Deploy

- Compose/Helm healthcheck на `/readyz`; порты health: agent `10055`, proxy `10053`,
  gateway `9092`.

---

## 4. Новые типы элементов данных

Введён общий контракт `Collector` (`internal/poller/collector.go`) с реестром и
классификацией ошибок (`Retryable` / `ErrorClass`).

Реализованы коллекторы:

| Тип | Описание | Параметры |
|-----|----------|-----------|
| HTTP agent (19) | HTTP-запрос | `params.url/method/body`, `headers`, проверка статуса, лимит ответа 1 MiB |
| Calculated (15) | Выражение | `params.expression`, напр. `last(system.cpu.util) * 2` |
| Aggregate (16) | Агрегация | `params.function` (min/max/avg/sum/count/last) + `params.key` |
| Dependent (18) | Из master-элемента | `master_item_id` |

Модель `Item` и схема расширены (миграция `00012`): `headers`, `auth_ref`, `timeout`,
`retries`, `proxy_id`, `security_profile_id` (плюс существующие `params`, `master_itemid`).

### SNMP polling (type 1)

- `OmnyGateway/internal/snmp` — polling GET/WALK/BULK (v1/v2c/v3, USM) через gosnmp;
- gRPC `GatewayService.CollectSNMP`;
- `OmnyServer/internal/poller` — `SNMPCollector` через omny-gateway (регистрируется при заданном `gateway` в конфиге).

### Полный контекст item в proxy.proto

`ProxyItem` теперь передаёт `params`, `headers`, `auth_ref`, `timeout`, `retries`,
`master_itemid`, `security_profile_id` — proxy получает полный контекст для
HTTP/calculated/dependent.

---

## 5. Производительность БД

### TimescaleDB compression (миграция `00013`)

Native compression включён для всех `history*`/`trends*`:

- `compress_segmentby = 'itemid'`, `compress_orderby = 'clock DESC'`;
- политика: history — через 7 дней, trends — через 30 дней.

### Индексы

- `idx_problem_open (r_eventid, eventid DESC)`;
- `idx_events_clock (clock DESC)`;
- `idx_auditlog_clock (clock DESC)`.

### Метрики БД

В `/metrics` добавлены:

- `omny_db_pool_acquired/total/idle/max/wait_count/wait_nanos` — пул соединений;
- `omny_db_query_count`, `omny_db_query_nanos_total` — латентность запросов.

### Prometheus-алерты

- `OmnyDBPoolSaturated` — пул занят > 90%;
- `OmnyDBQueryLatencyHigh` — средняя латентность > 200 мс.

---

## 6. Гибкий retention и downsampling

### Модель политик (миграция `00014`)

- `retention_policies` — политики хранения (`history_days`, `trends_days`,
  `compression_days`, `downsample_enabled`);
- `retention_bindings` — привязка политики к scope (`global`/`group`/`item`).

Резолвинг эффективной политики (`internal/retention`): приоритет **item > group > global**.

### Downsampling

- `trends_daily` (суточные) и `trends_weekly` (недельные) — рулоны часовых трендов;
- агрегатор выполняет daily/weekly downsampling по полным окнам (идемпотентно).

### Применение

- Housekeeper применяет per-item/group retention (global обрабатывает TimescaleDB);
- REST API: `/retention-policies`, `/retention-bindings` (CRUD + аудит).

---

## 7. Эскалации

Действие может ссылаться на схему эскалации (`escalation_id`). Эскалация — это
последовательность шагов, каждый срабатывает через `delay_seconds` после возникновения
проблемы.

- `internal/alerter/escalation.go` — `EscalationEngine.Evaluate` (с инъекцией времени);
- каждый шаг доставляется **ровно один раз** (по `alert_deliveries.escalation_step`);
- после всех шагов последний повторяется с интервалом `repeat_interval`, пока проблема
  не закрыта.

## 8. Recovery-операции

Операция действия с `op_type = "recovery"` выполняется при восстановлении проблемы:

- активные alerts помечаются `recovered` (status=3);
- уходит recovery-уведомление (`[RECOVERED] ...`);
- эскалации останавливаются.

Хук `trigger.Engine.SetOnRecovery` → `alerting.ProcessRecovery`.

## 9. Несколько операций в одном действии

Один action содержит список операций; каждая доставляется независимо (свой dedupe-ключ
`eventid:actionid:operationid`). Падение одной операции не блокирует остальные.

Модель (миграция `00015`): `escalation_id` (alerts/actions), `escalation_step`
(deliveries), `op_type`/`send_to`/`close_problem`/`ack_problem`/`set_severity`
(operations), `send_to`/`severity`/`delay_seconds` (escalation_steps),
`repeat_interval` (escalations).

---

## Проверка

```bash
cd OmnyServer && go build ./... && go vet ./... && go test ./...
cd OmnyFrontend && npm run build && npm run lint && npm test
```

Развёрнуто на vm-1. Все сервисы `(healthy)`, `/readyz` → 200, compression-политики
активны, эскалации проверены через API.
