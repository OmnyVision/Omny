# Issue 1: Алертинг (действия, медиа-типы, макросы, maintenance, корреляция)

Сервис: **OmnyServer** (+ OmnyFrontend).

## Статус

**Реализовано полностью** (миграции `00009`–`00015`, `00019`): базовый контур,
эскалации, recovery, несколько операций, корреляция событий, time periods,
расширенный suppression.

## Реализовано

1. **Действия (actions)** — условия (severity, имя проблемы, имя хоста) и операции
   (отправка уведомления через медиа-тип/пользователю).
2. **Alerter** — сопоставление события с действиями, создание `alerts` с
   dedupe-ключом и idempotency-ключом; `FOR UPDATE SKIP LOCKED` + `ON CONFLICT`.
3. **Медиа-типы** — `webhook` (JSON POST, SSRF-защита), `smtp`, `script` (allowlist).
4. **Доставка и повторы** — фоновый цикл, экспоненциальный backoff, лог `alert_deliveries`.
5. **Макросы** — `{TRIGGER.NAME}`, `{EVENT.ID}`.
6. **Maintenance** — активное окно подавляет уведомления, но сохраняет событие/проблему.
7. **Подавление событий** — `severity_min`/`name_contains`/`host_contains` +
   `item_id`/`host_id`/`trigger_id`/`tag_key`/`tag_value` + `active_until`.
8. **Эскалации** — `EscalationEngine` (шаги по `delay_seconds`, доставка ровно один раз,
   `repeat_interval`), recovery-операции (`ack`/`close`/`set_severity`).
9. **Корреляция событий** — `group_by` (`tag`/`host`/`trigger`), `link`/`suppress`,
   `correlation_state`, `event_correlation_links`.
10. **Time periods** — `TimePeriodIsActive` (день недели + интервал, пересечение полуночи).
11. **REST API** — `/actions`, `/mediatypes`, `/alerts` (+`/retry`, `/deliveries`,
    `/escalations`), `/timeperiods`, `/maintenance`, `/suppressions`, `/correlations`,
    `/escalations`, `/notification-templates`, `/user-media`.
12. **Фронтенд** — страницы Actions, Media Types, Maintenance, Alerts, Correlations, Time periods.

## Не реализовано (бэклог)

- **Полный резолвинг макросов** — `{HOST.NAME}`, `{ITEM.VALUE}` (нужна связь
  trigger → host/item в контексте уведомления).
- **Дополнительные медиа-типы** — SMS, HTML-шаблоны писем.
- **Условия по группам** — сейчас severity/name/host + теги (для корреляции).

## Затрагивает

- `OmnyServer/internal/alerting` — условия, корреляция, timeperiod, suppression.
- `OmnyServer/internal/alerter` — цикл доставки + эскалации.
- `OmnyServer/internal/notification` — медиа-типы и макросы.
- `OmnyServer/internal/store` — CRUD алертинг-сущностей.
- `OmnyServer/internal/api` — REST-эндпоинты.
- `OmnyFrontend/src/pages` — Actions, Media Types, Maintenance, Alerts, Correlations, Time periods.
