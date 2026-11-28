# Omny — Триггеры, события и проблемы

Механизм превращения метрик в **проблемы**.

---

## 1. Триггеры

Триггер — логическое выражение над значениями элементов данных. Когда выражение
истинно, возникает **проблема**.

### 1.1 Выражение

```
{host:item.function(param)}<operator><constant>
```

Пример:

```
{web-01:system.cpu.util.last()}>80
{web-01:vm.memory.size[pused].last()}>90
```

### 1.2 Функции (реализованы)

| Функция | Описание |
|---------|----------|
| `last()` | Последнее значение |
| `min()`, `max()`, `avg()` | Агрегаты за период |
| `sum()`, `count()` | Сумма/количество |
| `nodata()` | Отсутствие данных |
| `change()`, `diff()` | Изменение значения |

### 1.3 Операторы

`=`, `<>`, `>`, `<`, `>=`, `<=`, `and`, `or`, `not`, арифметика `+ - * /`.

### 1.4 Атрибуты триггера

- **priority** — severity (Not classified … Disaster);
- **status** — enabled/disabled;
- **tags** — теги (`map[string]string`), используются для корреляции событий (см. 4.7).

---

## 2. События и проблемы

- **Событие (event)** — факт изменения состояния (trigger fired / recovered).
- **Проблема (problem)** — активная проблема, открытая триггером; закрывается при
  восстановлении.

Жизненный цикл:

```mermaid
flowchart TD
    OK["OK"] -- "trigger fires" --> PROBLEM["PROBLEM"]
    PROBLEM -- "recovery" --> OK
```

Проблемы можно подтверждать (acknowledge) через API/UI.

---

## 3. REST API

- `GET/POST /triggers`, `GET/DELETE /triggers/{id}`
- `GET /problems`, `POST /problems/{id}/ack`
- `GET /events`

---

## 4. Алертинг (действия и уведомления)

При создании проблемы trigger engine вызывает **alerter**, который:

1. проверяет активные **окна обслуживания** — при наличии активного окна уведомления
   подавляются, но событие/проблема сохраняются;
2. проверяет **правила подавления** (`severity_min`, `name_contains`, `host_contains`);
3. сопоставляет событие с **действиями** (actions) по условиям (severity, имя проблемы,
   имя хоста);
4. для каждой операции действия создаёт **уведомление** (alert) с dedupe-ключом
   (`eventid:actionid:operationid`) и idempotency-ключом.

### 4.1 Каналы доставки (media types)

- `webhook` — POST JSON (`{subject, body, to}`);
- `smtp` — email через SMTP;
- `script` — внешний скрипт (выключен по умолчанию).

### 4.2 Доставка и повторы

Фоновый цикл (`internal/alerter`) выбирает pending-уведомления, доставляет их через
медиа-тип, логирует попытку в `alert_deliveries` и при ошибке повторяет с экспоненциальной
задержкой (по умолчанию до 5 попыток, база 30 с).

### 4.3 Макросы

В subject/message поддерживаются `{TRIGGER.NAME}` и `{EVENT.ID}`. Макросы
`{HOST.NAME}`/`{ITEM.VALUE}` пока не резолвятся (нужна связь trigger → host/item).

### 4.4 Эскалации

Действие может ссылаться на схему эскалации (`escalation_id`). Эскалация — это
последовательность шагов, каждый срабатывает через `delay_seconds` после возникновения
проблемы. Движок (`internal/alerter/escalation.go`) доставляет каждый шаг **ровно один
раз** (по `alert_deliveries.escalation_step`); после всех шагов последний повторяется с
интервалом `repeat_interval`, пока проблема не закрыта.

### 4.5 Recovery-операции

Операция действия с `op_type = "recovery"` выполняется при восстановлении проблемы:
активные alerts помечаются `recovered`, уходит recovery-уведомление (`[RECOVERED] ...`),
эскалации останавливаются.

### 4.6 Несколько операций в одном действии

Один action содержит список операций; каждая доставляется независимо (свой dedupe-ключ
`eventid:actionid:operationid`). Падение одной операции не блокирует остальные.

### 4.7 Корреляция событий

Правила корреляции (`/correlations`) группируют вторичные события под root-проблемой по
признаку `group_by` (`tag`/`host`/`trigger`). Действие `link` связывает вторичное событие
с root (видно как child), `suppress` — подавляет уведомление. Вторичные события не
создают отдельных уведомлений. Связи хранятся в `event_correlation_links` и доступны
через `GET /events/{id}/correlations`.

### 4.8 Периоды времени (time periods)

`/timeperiods` — повторяющиеся расписания (день недели + интервал `HH:MM`). Окно
обслуживания может ссылаться на time period (`timeperiodid`): уведомления подавляются
только в активные часы расписания.

### 4.9 Расширенный suppression

Правила подавления поддерживают условия по `item_id`/`host_id`/`trigger_id`/`tag_key`/
`tag_value` и срок действия `active_until` (epoch-секунды).

---

## 5. REST API (алертинг)

- `GET/POST /actions`, `GET/PUT/DELETE /actions/{id}`
- `GET/POST /mediatypes`, `GET/PUT/DELETE /mediatypes/{id}`
- `GET /alerts`, `GET /alerts/{id}`, `POST /alerts/{id}/retry`, `GET /alerts/{id}/deliveries`
- `GET /alerts/{id}/escalations` — история доставок эскалации
- `GET/POST /maintenance`, `PUT/DELETE /maintenance/{id}`
- `GET/POST /suppressions`, `GET/PUT/DELETE /suppressions/{id}`
- `GET/POST /correlations`, `GET/PUT/DELETE /correlations/{id}`, `GET /events/{id}/correlations`
- `GET/POST /timeperiods`, `GET/PUT/DELETE /timeperiods/{id}`
- `GET/POST /escalations`, `GET/PUT/DELETE /escalations/{id}`, `GET/POST /escalations/{id}/steps`

---

## 6. Что ещё не реализовано

- полный резолвинг макросов `{HOST.NAME}`, `{ITEM.VALUE}`;
- SMS/media-типы, HTML-шаблоны писем.

Подробнее — [issue/issue_01_alerting.md](issue/issue_01_alerting.md).
