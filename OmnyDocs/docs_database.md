# Omny — База данных

Схема хранения конфигурации и метрик.

---

## 1. Выбор СУБД

**PostgreSQL** — для конфигурации (хосты, элементы, триггеры, шаблоны, пользователи).
**TimescaleDB** (расширение PostgreSQL) — для истории и трендов (гипертаблицы, retention).

---

## Журналы ВМ

После миграции OmnyLogs пишет в отдельную PostgreSQL `omny_logs`. Таблица `vm_logs` содержит текст и метаданные записей, `log_receipts` хранит квитанции для обработки повторных отправок, `log_hosts` — локальный каталог хостов. Срок хранения записей задаёт `LOGS_RETENTION_DAYS`. Квитанции сохраняются после очистки текста. В основной БД миграция 00035 удаляет старую `vm_logs` и квитанции `ingest_receipts.value_type = -1`. История элементов данных `history_log` и реестр `sample_owners` сохраняются.

## 2. Схема конфигурации (реализованные таблицы)

| Таблица | Назначение |
|---------|-----------|
| `hosts` | Хосты (имя, статус) |
| `hstgrp`, `hosts_groups` | Группы хостов и связи |
| `interface` | Сетевые интерфейсы хостов |
| `items` | Элементы данных (ключ, тип, интервал, единицы) |
| `applications`, `items_applications` | Приложения и связи |
| `templates`, `hosts_templates` | Шаблоны и привязка к хостам |
| `hostmacro` | Макросы хостов/шаблонов |
| `triggers` | Триггеры (выражение, приоритет) |
| `functions` | Связь триггер ↔ элемент |
| `events` | События |
| `problem` | Проблемы (жизненный цикл) |
| `template_links` | Наследование шаблонов (заготовка) |
| `autoreg_host` | Правила авторегистрации |
| `discovery_rule`, `dchecks`, `dhosts` | Сетевое обнаружение |
| `lld_rule`, `item_discovery` | LLD (заготовка, движок не реализован) |
| `dashboards`, `widget` | Дашборды и виджеты |
| `services`, `services_links`, `service_problem` | IT-сервисы |
| `users` | Пользователи (JWT + bcrypt) |
| `auditlog` | Аудит изменений |
| `item_state` | Последнее успешное значение элемента (`last_clock`) |
| `media_types` | Медиа-типы уведомлений (webhook/SMTP/script) |
| `actions` | Действия автоматического реагирования |
| `action_conditions` | Условия срабатывания действия |
| `action_operations` | Операции действия (отправка уведомления) |
| `user_media` | Привязка пользователя к медиа-типу (адрес доставки) |
| `alerts` | Уведомления по событиям (статус, retries, dedupe/idempotency) |
| `alert_deliveries` | Попытки доставки уведомления |
| `timeperiods` | Периоды времени (для эскалаций/обслуживания) |
| `maintenance_windows` | Окна обслуживания |
| `event_suppressions` | Правила подавления событий |
| `event_correlations` | Правила корреляции событий (таблица, движок частично) |
| `escalations`, `escalation_steps` | Эскалации и их шаги (таблицы, движок не подключён) |
| `notification_templates` | Шаблоны сообщений |
| `event_tags` | Теги событий |
| `retention_policies` | Политики хранения (history/trends/compression/downsampling) |
| `retention_bindings` | Привязка политики к scope (global/group/item) |
| `preprocessing_state` | Персистентное состояние stateful-шагов предобработки (delta/delta_per_second/throttling) |
| `worker_leases` | Лизинги worker'ов (fencing tokens) для шардирования опроса |

---

## 3. Схема метрик (TimescaleDB)

| Таблица | Тип значения |
|---------|-------------|
| `history` | float |
| `history_uint` | unsigned integer |
| `history_str` | короткие строки |
| `history_text` | длинный текст |
| `history_log` | логи |

Тренды: `trends` (float) и `trends_uint` (integer) — почасовые агрегаты min/avg/max/num.

Downsampling: `trends_daily`/`trends_weekly` (float) и `trends_daily_uint`/`trends_weekly_uint`
(unsigned) — более грубые агрегаты часовых трендов для долгого хранения. Downsampling
выполняется только если включён флагом `downsample_enabled` в retention-политике.

Все метрические таблицы — **гипертаблицы** (партиционирование по `clock`).

---

## 4. Retention-политики

- история: 90 дней (`drop_created_before`);
- тренды: 365 дней.

Реализуются политиками TimescaleDB (миграция `00007`), плюс фоновый `housekeeper`
чистит события/аудит/закрытые проблемы.

## 4.1 Сжатие (compression)

TimescaleDB native compression включён для всех `history*`/`trends*` (миграция `00013`):

- `compress_segmentby = 'itemid'`, `compress_orderby = 'clock DESC'`;
- политика сжатия: history — через 7 дней, trends — через 30 дней.

Так как временная ось — целочисленная (epoch-секунды), `compress_after` задаётся целым
числом секунд (604800 / 2592000), а не интервалом.

> Поле `compression_days` в `retention_policies` пока информационное: сжатие задаётся
> глобально (миграция `00013`), per-policy сжатие не применяется.

## 4.2 Индексы

- `idx_history_itemid_clock`, `idx_history_uint_itemid_clock` — выборка истории;
- `idx_problem_open (r_eventid, eventid DESC)` — открытые проблемы;
- `idx_events_clock (clock DESC)` — последние события;
- `idx_auditlog_clock (clock DESC)` — журнал аудита;
- `idx_alerts_status_next (status, next_attempt_at)` — очередь уведомлений.

---

## 5. Миграции

Встроенные миграции (goose-совместимые) в `OmnyServer/internal/store/migrations`,
применяются автоматически при старте сервера. Версии `00001`–`00022`:

| Версия | Содержимое |
|--------|-----------|
| `00001` | hosts, items, groups, interface, applications, templates, history*/trends* |
| `00002` | triggers, functions, events, problem |
| `00003` | template_links, autoreg_host, discovery_rule, dchecks, dhosts, lld_rule, item_discovery |
| `00004` | timestamps для templates |
| `00005` | dashboards, widget, services |
| `00006` | users, auditlog |
| `00007` | retention-политики TimescaleDB |
| `00008` | item_state (freshness/availability) |
| `00009` | alerting-таблицы (media_types, actions, alerts, maintenance, …) |
| `00010` | subject/message в alerts |
| `00011` | template_versions, template_macros |
| `00012` | item collectors: headers, auth_ref, timeout, retries, proxy_id, security_profile_id |
| `00013` | TimescaleDB compression + индексы (problem/events/auditlog) |
| `00014` | retention_policies, retention_bindings, trends_daily, trends_weekly |
| `00015` | alerting: escalation_id, escalation_step, op_type/send_to/recovery, escalation step fields |
| `00016` | templateid на triggers |
| `00017` | items.hostid nullable (template items) |
| `00018` | trends_daily_uint, trends_weekly_uint (downsampling unsigned) |
| `00019` | correlation columns + correlation_state + event_correlation_links + suppression fields |
| `00020` | LLD: item/trigger prototypes, lld_filters, lld_overrides, discovered_objects, lld_runs, grace_period |
| `00021` | lld_rule timestamps |
| `00022` | preprocessing_state (stateful-шаги предобработки) |
| `00023` | идемпотентность: unique-индексы trends/alerts.dedupe_key |
| `00024` | template_import_reports (отчёты XML-импорта) |
| `00025` | worker_leases (fencing tokens для шардирования) |
