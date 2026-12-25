# Триггеры, события и правила уведомлений

Все пути в этом разделе начинаются с `/api/v1`. В примерах списков показана максимум одна запись. Сервер может вернуть больше. Числовые ID взяты из тестовой базы. Используйте ID, полученные в своей сессии. [Авторизация, ошибки и типы полей](../docs_api.md)

## GET /actions

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/actions
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "actionid": 3,
      "name": "audit-d537",
      "status": 1,
      "esc_period": "",
      "created_by": 1,
      "created_at": "2026-11-28T04:27:12.012856Z",
      "updated_at": "2026-11-28T04:27:13.23607Z"
    }
  ]
}
```

## POST /actions

Поля тела запроса — [Action](fields.md#action).

Сохраняет действие.

Доступ — config_admin или admin.

```http
POST /api/v1/actions
Content-Type: application/json

{"name": "audit-d537", "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "actionid": 3,
    "name": "audit-d537",
    "status": 1,
    "esc_period": "",
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.012856Z",
    "updated_at": "2026-11-28T04:27:12.012856Z"
  }
}
```

## GET /actions/{id}

conditions и operations возвращаются рядом с result.

Доступ — любая роль с JWT.

```http
GET /api/v1/actions/3
```

Ответ — HTTP 200.

```json
{
  "conditions": null,
  "operations": null,
  "result": {
    "actionid": 3,
    "name": "audit-d537",
    "status": 1,
    "esc_period": "",
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.012856Z",
    "updated_at": "2026-11-28T04:27:13.23607Z"
  }
}
```

## PUT /actions/{id}

Поля тела запроса — [Action](fields.md#action).

Обновляет действие.

Доступ — config_admin или admin.

```http
PUT /api/v1/actions/3
Content-Type: application/json

{"name": "audit-d537", "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "actionid": 3,
    "name": "audit-d537",
    "status": 1,
    "esc_period": "",
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /actions/{id}

Удаляет действие.

Доступ — config_admin или admin.

```http
DELETE /api/v1/actions/3
```

Ответ — HTTP 204 с пустым телом.

## GET /alerts

У уведомления о восстановлении `eventid` указывает на событие со значением
0. Для проверки попыток используйте `GET /api/v1/alerts/{id}/deliveries`
с идентификатором этого уведомления. Отменённая исходная тревога остаётся
в статусе 3.

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/alerts
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "alertid": 3,
      "eventid": 3,
      "actionid": 3,
      "status": 0,
      "retries": 0,
      "next_attempt_at": 1795840033,
      "last_error": "",
      "sent_at": 0,
      "dedupe_key": "",
      "idempotency_key": "",
      "subject": "",
      "message": "",
      "created_at": "2026-11-28T04:27:12.608045Z"
    }
  ]
}
```

## GET /alerts/{id}

Возвращает уведомление.

Доступ — любая роль с JWT.

```http
GET /api/v1/alerts/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "alertid": 3,
    "eventid": 3,
    "actionid": 3,
    "status": 0,
    "retries": 0,
    "next_attempt_at": 1795840033,
    "last_error": "",
    "sent_at": 0,
    "dedupe_key": "",
    "idempotency_key": "",
    "subject": "",
    "message": "",
    "created_at": "2026-11-28T04:27:12.608045Z"
  }
}
```

## GET /alerts/{id}/deliveries

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/alerts/3/deliveries
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "deliveryid": 2,
      "alertid": 3,
      "attempt": 1,
      "status": 2,
      "error": "",
      "sent_at": 0,
      "created_at": "2026-11-28T04:27:13.095102Z"
    }
  ]
}
```

## GET /alerts/{id}/escalations

Возвращает попытки доставки этого alert, как /deliveries. У попытки может быть escalation_step.

Доступ — любая роль с JWT.

```http
GET /api/v1/alerts/3/escalations
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "deliveryid": 2,
      "alertid": 3,
      "attempt": 1,
      "status": 2,
      "error": "",
      "sent_at": 0,
      "created_at": "2026-11-28T04:27:13.095102Z"
    }
  ]
}
```

## POST /alerts/{id}/retry

Ставит неудавшуюся доставку (статус 2) в очередь или ускоряет отложенную
обычную доставку без аренды (статус 0). Сервер назначает `next_attempt_at`
на текущее время БД, сохраняет `retries`, историю и ключи. Ответ 200 подтверждает
только постановку. Если лимит попыток уже исчерпан, следующий отказ снова
завершит доставку со статусом 2.

Неизвестный ID возвращает 404. При конфликте сервер возвращает 409
с кодом `conflict`. Это относится к уже готовым, занятым, отправленным
и отменённым записям, ожидающему шагу эскалации и закрытому или удалённому
открытию. Для восстановления с ключом `recovery:v2:` удаление закрытой
проблемы до повтора также даёт 409. После ответа 200 очистка по сроку
хранения сохраняет событие и связь с проблемой, пока уведомление ожидает
доставки.

При двух одновременных запросах для одной ошибки только один
может поставить её на повтор. Принудительная повторная отправка успешного
уведомления этим методом не поддерживается.

Доступ — config_admin или admin.

```http
POST /api/v1/alerts/3/retry
```

Ответ — HTTP 200.

```json
{
  "result": {
    "alertid": 3,
    "eventid": 3,
    "actionid": 3,
    "status": 0,
    "retries": 0,
    "next_attempt_at": 1795840033,
    "last_error": "",
    "sent_at": 0,
    "dedupe_key": "",
    "idempotency_key": "",
    "subject": "",
    "message": "",
    "created_at": "2026-11-28T04:27:12.608045Z"
  }
}
```

## GET /correlations

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/correlations
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "correlationid": 3,
      "name": "audit-d537",
      "conditions": {},
      "operations": {},
      "group_by": "host",
      "group_key": "",
      "action": "link",
      "status": 1,
      "created_by": 1,
      "created_at": "2026-11-28T04:27:12.02331Z",
      "updated_at": "2026-11-28T04:27:13.24354Z"
    }
  ]
}
```

## POST /correlations

Поля тела запроса — [EventCorrelation](fields.md#eventcorrelation).

Сохраняет правило корреляции.

Доступ — config_admin или admin.

```http
POST /api/v1/correlations
Content-Type: application/json

{"name": "audit-d537", "conditions": {}, "operations": {}, "group_by": "host", "action": "link", "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "correlationid": 3,
    "name": "audit-d537",
    "conditions": {},
    "operations": {},
    "group_by": "host",
    "group_key": "",
    "action": "link",
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.02331Z",
    "updated_at": "2026-11-28T04:27:12.02331Z"
  }
}
```

## GET /correlations/{id}

Возвращает правило корреляции.

Доступ — любая роль с JWT.

```http
GET /api/v1/correlations/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "correlationid": 3,
    "name": "audit-d537",
    "conditions": {},
    "operations": {},
    "group_by": "host",
    "group_key": "",
    "action": "link",
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.02331Z",
    "updated_at": "2026-11-28T04:27:13.24354Z"
  }
}
```

## PUT /correlations/{id}

Поля тела запроса — [EventCorrelation](fields.md#eventcorrelation).

Обновляет правило корреляции.

Доступ — config_admin или admin.

```http
PUT /api/v1/correlations/3
Content-Type: application/json

{"name": "audit-d537", "conditions": {}, "operations": {}, "group_by": "host", "action": "link", "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "correlationid": 3,
    "name": "audit-d537",
    "conditions": {},
    "operations": {},
    "group_by": "host",
    "group_key": "",
    "action": "link",
    "status": 1,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /correlations/{id}

Удаляет правило корреляции.

Доступ — config_admin или admin.

```http
DELETE /api/v1/correlations/3
```

Ответ — HTTP 204 с пустым телом.

## GET /escalations

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/escalations
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "escalationid": 3,
      "name": "audit-d537",
      "status": 1,
      "repeat_interval": 0,
      "created_by": 1,
      "created_at": "2026-11-28T04:27:12.025329Z",
      "updated_at": "2026-11-28T04:27:13.244951Z"
    }
  ]
}
```

## POST /escalations

Поля тела запроса — [Escalation](fields.md#escalation).

Сохраняет эскалацию.

Доступ — config_admin или admin.

```http
POST /api/v1/escalations
Content-Type: application/json

{"name": "audit-d537", "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "escalationid": 3,
    "name": "audit-d537",
    "status": 1,
    "repeat_interval": 1800,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.025329Z",
    "updated_at": "2026-11-28T04:27:12.025329Z"
  }
}
```

## GET /escalations/{id}

steps возвращается рядом с result.

Доступ — любая роль с JWT.

```http
GET /api/v1/escalations/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "escalationid": 3,
    "name": "audit-d537",
    "status": 1,
    "repeat_interval": 0,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.025329Z",
    "updated_at": "2026-11-28T04:27:13.244951Z"
  },
  "steps": [
    {
      "stepid": 3,
      "escalationid": 3,
      "step": 1,
      "delay": "1m",
      "delay_seconds": 0,
      "operationtype": 0,
      "subject": "",
      "message": ""
    }
  ]
}
```

## PUT /escalations/{id}

Поля тела запроса — [Escalation](fields.md#escalation).

Обновляет эскалацию.

Доступ — config_admin или admin.

```http
PUT /api/v1/escalations/3
Content-Type: application/json

{"name": "audit-d537", "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "escalationid": 3,
    "name": "audit-d537",
    "status": 1,
    "repeat_interval": 0,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /escalations/{id}

Удаляет эскалацию.

Доступ — config_admin или admin.

```http
DELETE /api/v1/escalations/3
```

Ответ — HTTP 204 с пустым телом.

## GET /escalations/{id}/steps

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/escalations/3/steps
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "stepid": 3,
      "escalationid": 3,
      "step": 1,
      "delay": "1m",
      "delay_seconds": 0,
      "operationtype": 0,
      "subject": "",
      "message": ""
    }
  ]
}
```

## POST /escalations/{id}/steps

Поля тела запроса — [EscalationStep](fields.md#escalationstep).

Сохраняет шаг эскалации.

Доступ — config_admin или admin.

```http
POST /api/v1/escalations/3/steps
Content-Type: application/json

{"step": 1, "delay": "1m", "send_to": []}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "stepid": 3,
    "escalationid": 3,
    "step": 1,
    "delay": "1m",
    "delay_seconds": 0,
    "operationtype": 0,
    "subject": "",
    "message": ""
  }
}
```

## GET /events

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/events
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "eventid": 3,
      "source": 0,
      "object": 0,
      "objectid": 5,
      "clock": 1795840032,
      "value": 1,
      "name": "test",
      "severity": 0
    }
  ]
}
```

## GET /events/{id}/correlations

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/events/3/correlations
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "linkid": 2,
      "correlationid": 3,
      "root_eventid": 3,
      "child_eventid": 4,
      "created_at": "2026-11-28T04:27:13.217358Z"
    }
  ]
}
```

## GET /maintenance

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/maintenance
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "maintenanceid": 3,
      "name": "audit-d537",
      "active_since": 0,
      "active_till": 0,
      "status": 1,
      "created_by": 1,
      "created_at": "2026-11-28T04:27:12.018366Z",
      "updated_at": "2026-11-28T04:27:13.240676Z"
    }
  ]
}
```

## POST /maintenance

Поля тела запроса — [MaintenanceWindow](fields.md#maintenancewindow).

Сохраняет окно обслуживания.

Доступ — config_admin или admin.

```http
POST /api/v1/maintenance
Content-Type: application/json

{"name": "audit-d537", "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "maintenanceid": 3,
    "name": "audit-d537",
    "active_since": 0,
    "active_till": 0,
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.018366Z",
    "updated_at": "2026-11-28T04:27:12.018366Z"
  }
}
```

## PUT /maintenance/{id}

Поля тела запроса — [MaintenanceWindow](fields.md#maintenancewindow).

Обновляет окно обслуживания.

Доступ — config_admin или admin.

```http
PUT /api/v1/maintenance/3
Content-Type: application/json

{"name": "audit-d537", "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "maintenanceid": 3,
    "name": "audit-d537",
    "active_since": 0,
    "active_till": 0,
    "status": 1,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /maintenance/{id}

Удаляет окно обслуживания.

Доступ — config_admin или admin.

```http
DELETE /api/v1/maintenance/3
```

Ответ — HTTP 204 с пустым телом.

## GET /mediatypes

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/mediatypes
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "mediatypeid": 3,
      "name": "audit-d537",
      "type": "webhook",
      "config": {},
      "status": 1,
      "created_by": 1,
      "created_at": "2026-11-28T04:27:12.010573Z",
      "updated_at": "2026-11-28T04:27:13.23753Z"
    }
  ]
}
```

## POST /mediatypes

Поля тела запроса — [MediaType](fields.md#mediatype).

Сохраняет медиа-тип.

Доступ — config_admin или admin.

```http
POST /api/v1/mediatypes
Content-Type: application/json

{"name": "audit-d537", "type": "webhook", "config": {}, "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "mediatypeid": 3,
    "name": "audit-d537",
    "type": "webhook",
    "config": {},
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.010573Z",
    "updated_at": "2026-11-28T04:27:12.010573Z"
  }
}
```

## GET /mediatypes/{id}

Возвращает медиа-тип.

Доступ — любая роль с JWT.

```http
GET /api/v1/mediatypes/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "mediatypeid": 3,
    "name": "audit-d537",
    "type": "webhook",
    "config": {},
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.010573Z",
    "updated_at": "2026-11-28T04:27:13.23753Z"
  }
}
```

## PUT /mediatypes/{id}

Поля тела запроса — [MediaType](fields.md#mediatype).

Обновляет медиа-тип.

Доступ — config_admin или admin.

```http
PUT /api/v1/mediatypes/3
Content-Type: application/json

{"name": "audit-d537", "type": "webhook", "config": {}, "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "mediatypeid": 3,
    "name": "audit-d537",
    "type": "webhook",
    "config": {},
    "status": 1,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /mediatypes/{id}

Удаляет медиа-тип.

Доступ — config_admin или admin.

```http
DELETE /api/v1/mediatypes/3
```

Ответ — HTTP 204 с пустым телом.

## GET /notification-templates

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/notification-templates
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "templateid": 3,
      "name": "audit-d537",
      "subject": "Test",
      "body": "Message",
      "created_at": "2026-11-28T04:27:12.027486Z",
      "updated_at": "2026-11-28T04:27:12.027486Z"
    }
  ]
}
```

## POST /notification-templates

Поля тела запроса — [NotificationTemplate](fields.md#notificationtemplate).

Сохраняет шаблон уведомления.

Доступ — config_admin или admin.

```http
POST /api/v1/notification-templates
Content-Type: application/json

{"name": "audit-d537", "subject": "Test", "body": "Message"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "templateid": 3,
    "name": "audit-d537",
    "subject": "Test",
    "body": "Message",
    "created_at": "2026-11-28T04:27:12.027486Z",
    "updated_at": "2026-11-28T04:27:12.027486Z"
  }
}
```

## DELETE /notification-templates/{id}

Удаляет шаблон уведомления.

Доступ — config_admin или admin.

```http
DELETE /api/v1/notification-templates/3
```

Ответ — HTTP 204 с пустым телом.

## GET /problems

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/problems
```

Ответ — HTTP 200.

```json
{"result": [{"eventid": 3, "objectid": 5, "clock": 1795840032, "severity": 0, "name": "test", "acknowledged": 1}]}
```

## POST /problems/{id}/ack

id обозначает eventid проблемы. Устанавливает acknowledged=1.

Доступ — operator или admin.

```http
POST /api/v1/problems/3/ack
```

Ответ — HTTP 200.

```json
{"result": {"eventid": 3}}
```

## GET /suppressions

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/suppressions
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "suppressionid": 3,
      "name": "audit-d537",
      "conditions": {},
      "active_until": 0,
      "status": 1,
      "created_by": 1,
      "created_at": "2026-11-28T04:27:12.021156Z",
      "updated_at": "2026-11-28T04:27:13.242084Z"
    }
  ]
}
```

## POST /suppressions

Поля тела запроса — [EventSuppression](fields.md#eventsuppression).

Сохраняет правило подавления.

Доступ — config_admin или admin.

```http
POST /api/v1/suppressions
Content-Type: application/json

{"name": "audit-d537", "conditions": {}, "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "suppressionid": 3,
    "name": "audit-d537",
    "conditions": {},
    "active_until": 0,
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.021156Z",
    "updated_at": "2026-11-28T04:27:12.021156Z"
  }
}
```

## GET /suppressions/{id}

Возвращает правило подавления.

Доступ — любая роль с JWT.

```http
GET /api/v1/suppressions/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "suppressionid": 3,
    "name": "audit-d537",
    "conditions": {},
    "active_until": 0,
    "status": 1,
    "created_by": 1,
    "created_at": "2026-11-28T04:27:12.021156Z",
    "updated_at": "2026-11-28T04:27:13.242084Z"
  }
}
```

## PUT /suppressions/{id}

Поля тела запроса — [EventSuppression](fields.md#eventsuppression).

Обновляет правило подавления.

Доступ — config_admin или admin.

```http
PUT /api/v1/suppressions/3
Content-Type: application/json

{"name": "audit-d537", "conditions": {}, "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "suppressionid": 3,
    "name": "audit-d537",
    "conditions": {},
    "active_until": 0,
    "status": 1,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /suppressions/{id}

Удаляет правило подавления.

Доступ — config_admin или admin.

```http
DELETE /api/v1/suppressions/3
```

Ответ — HTTP 204 с пустым телом.

## GET /timeperiods

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/timeperiods
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "timeperiodid": 3,
      "name": "audit-d537",
      "config": {},
      "created_at": "2026-11-28T04:27:12.015808Z",
      "updated_at": "2026-11-28T04:27:13.238875Z"
    }
  ]
}
```

## POST /timeperiods

Поля тела запроса — [TimePeriod](fields.md#timeperiod).

Сохраняет период времени.

Доступ — config_admin или admin.

```http
POST /api/v1/timeperiods
Content-Type: application/json

{"name": "audit-d537", "config": {}}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "timeperiodid": 3,
    "name": "audit-d537",
    "config": {},
    "created_at": "2026-11-28T04:27:12.015808Z",
    "updated_at": "2026-11-28T04:27:12.015808Z"
  }
}
```

## GET /timeperiods/{id}

Возвращает период времени.

Доступ — любая роль с JWT.

```http
GET /api/v1/timeperiods/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "timeperiodid": 3,
    "name": "audit-d537",
    "config": {},
    "created_at": "2026-11-28T04:27:12.015808Z",
    "updated_at": "2026-11-28T04:27:13.238875Z"
  }
}
```

## PUT /timeperiods/{id}

Поля тела запроса — [TimePeriod](fields.md#timeperiod).

Обновляет период времени.

Доступ — config_admin или admin.

```http
PUT /api/v1/timeperiods/3
Content-Type: application/json

{"name": "audit-d537", "config": {}}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "timeperiodid": 3,
    "name": "audit-d537",
    "config": {},
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /timeperiods/{id}

Удаляет период времени.

Доступ — config_admin или admin.

```http
DELETE /api/v1/timeperiods/3
```

Ответ — HTTP 204 с пустым телом.

## GET /triggers

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/triggers
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "triggerid": 2,
      "description": "Trigger disk",
      "expression": "1=1",
      "priority": 0,
      "status": 0,
      "url": "",
      "created_at": "2026-11-28T04:24:08.713994Z",
      "updated_at": "2026-11-28T04:24:08.713994Z"
    }
  ]
}
```

## POST /triggers

Поля тела запроса — [Trigger](fields.md#trigger).

Поле `expression` обязательно. Сервер проверяет синтаксис и аргументы во всех ветвях. Для самостоятельного правила хост и ключ каждого элемента должны существовать. При успехе сервер возвращает HTTP 201 с созданным правилом. Правило и связи с элементами сохраняются вместе.

Например, `{web-01:heartbeat.nodata(5m)}=1` проверяет отсутствие измерений за пять минут. Нулевой период, неизвестная единица, лишний параметр или отсутствующий элемент дают HTTP 400 без частичной записи. См. [окна и отсутствие данных](../docs_triggers_events.md#окна-и-отсутствие-данных).

Доступ — config_admin или admin.

```http
POST /api/v1/triggers
Content-Type: application/json

{"description": "verify", "expression": "1=1", "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "triggerid": 5,
    "description": "verify",
    "expression": "1=1",
    "priority": 0,
    "status": 1,
    "url": "",
    "created_at": "2026-11-28T04:27:12.03784Z",
    "updated_at": "2026-11-28T04:27:12.03784Z"
  }
}
```

## GET /triggers/{id}

Возвращает триггер.

Доступ — любая роль с JWT.

```http
GET /api/v1/triggers/5
```

Ответ — HTTP 200.

```json
{
  "result": {
    "triggerid": 5,
    "description": "verify",
    "expression": "1=1",
    "priority": 0,
    "status": 1,
    "url": "",
    "created_at": "2026-11-28T04:27:12.03784Z",
    "updated_at": "2026-11-28T04:27:12.03784Z"
  }
}
```

## DELETE /triggers/{id}

Удаляет триггер.

Доступ — config_admin или admin.

```http
DELETE /api/v1/triggers/5
```

Ответ — HTTP 204 с пустым телом.

## POST /user-media

Поля тела запроса — [UserMedia](fields.md#usermedia).

Сохраняет контакт пользователя.

Доступ — config_admin или admin.

```http
POST /api/v1/user-media
Content-Type: application/json

{"userid": 1, "mediatypeid": 3, "sendto": "local", "period": "1-7,00:00-24:00"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "usermediaid": 3,
    "userid": 1,
    "mediatypeid": 3,
    "sendto": "local",
    "active": 0,
    "severity": 0,
    "period": "1-7,00:00-24:00"
  }
}
```

## DELETE /user-media/{id}

Удаляет контакт пользователя.

Доступ — config_admin или admin.

```http
DELETE /api/v1/user-media/3
```

Ответ — HTTP 204 с пустым телом.

## GET /users/{id}/media

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/users/1/media
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "usermediaid": 3,
      "userid": 1,
      "mediatypeid": 3,
      "sendto": "local",
      "active": 0,
      "severity": 0,
      "period": "1-7,00:00-24:00"
    }
  ]
}
```
