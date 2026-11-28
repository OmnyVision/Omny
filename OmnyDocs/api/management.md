# Дашборды, сервисы и хранение данных

Все пути в этом разделе начинаются с `/api/v1`. В примерах списков показана максимум одна запись. Сервер может вернуть больше. Числовые ID взяты из тестовой базы. Используйте ID, полученные в своей сессии. [Авторизация, ошибки и типы полей](../docs_api.md)

## GET /dashboards

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/dashboards
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "dashboardid": 1,
      "name": "audit-b6ab",
      "private": 0,
      "created_at": "2026-11-28T04:24:08.066253Z",
      "updated_at": "2026-11-28T04:24:08.066253Z"
    }
  ]
}
```

## POST /dashboards

Поля тела запроса — [Dashboard](fields.md#dashboard).

Сохраняет дашборд.

Доступ — config_admin или admin.

```http
POST /api/v1/dashboards
Content-Type: application/json

{"name": "audit-d537"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "dashboardid": 3,
    "name": "audit-d537",
    "private": 0,
    "created_at": "2026-11-28T04:27:12.004931Z",
    "updated_at": "2026-11-28T04:27:12.004931Z"
  }
}
```

## GET /dashboards/{id}/widgets

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/dashboards/3/widgets
```

Ответ — HTTP 200.

```json
{"result": [{"widgetid": 3, "dashboardid": 3, "type": "graph", "name": "Graph", "config": {}}]}
```

## POST /dashboards/{id}/widgets

Поля тела запроса — [Widget](fields.md#widget).

Сохраняет виджет.

Доступ — config_admin или admin.

```http
POST /api/v1/dashboards/3/widgets
Content-Type: application/json

{"type": "graph", "name": "Graph", "config": {}}
```

Ответ — HTTP 201.

```json
{"result": {"widgetid": 3, "dashboardid": 3, "type": "graph", "name": "Graph", "config": {}}}
```

## GET /retention-bindings

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/retention-bindings
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "bindingid": 3,
      "policyid": 3,
      "scope_type": "item",
      "scope_id": 1,
      "created_at": "2026-11-28T04:27:12.044616Z"
    }
  ]
}
```

## POST /retention-bindings

Поля тела запроса — [RetentionBinding](fields.md#retentionbinding).

Связывает policyid со scope_type (global, group или item). Для item или group укажите scope_id соответствующего объекта.

Доступ — config_admin или admin.

```http
POST /api/v1/retention-bindings
Content-Type: application/json

{"policyid": 3, "scope_type": "item", "scope_id": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "bindingid": 3,
    "policyid": 3,
    "scope_type": "item",
    "scope_id": 1,
    "created_at": "2026-11-28T04:27:12.044616Z"
  }
}
```

## DELETE /retention-bindings/{id}

Удаляет привязку политики.

Доступ — config_admin или admin.

```http
DELETE /api/v1/retention-bindings/3
```

Ответ — HTTP 204 с пустым телом.

## GET /retention-policies

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/retention-policies
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "policyid": 3,
      "name": "audit-d537",
      "history_days": 7,
      "trends_days": 30,
      "downsample_enabled": false,
      "created_at": "2026-11-28T04:27:12.029254Z",
      "updated_at": "2026-11-28T04:27:13.246553Z"
    }
  ]
}
```

## POST /retention-policies

Поля тела запроса — [RetentionPolicy](fields.md#retentionpolicy).

history_days и trends_days задаются в днях. При создании неположительные значения заменяются 90 и 365 днями соответственно.

Доступ — config_admin или admin.

```http
POST /api/v1/retention-policies
Content-Type: application/json

{"name": "audit-d537", "history_days": 7, "trends_days": 30}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "policyid": 3,
    "name": "audit-d537",
    "history_days": 7,
    "trends_days": 30,
    "downsample_enabled": false,
    "created_at": "2026-11-28T04:27:12.029254Z",
    "updated_at": "2026-11-28T04:27:12.029254Z"
  }
}
```

## PUT /retention-policies/{id}

Поля тела запроса — [RetentionPolicy](fields.md#retentionpolicy).

Обновляет политику хранения.

Доступ — config_admin или admin.

```http
PUT /api/v1/retention-policies/3
Content-Type: application/json

{"name": "audit-d537", "history_days": 7, "trends_days": 30}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "policyid": 3,
    "name": "audit-d537",
    "history_days": 7,
    "trends_days": 30,
    "downsample_enabled": false,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /retention-policies/{id}

Удаляет политику хранения.

Доступ — config_admin или admin.

```http
DELETE /api/v1/retention-policies/3
```

Ответ — HTTP 204 с пустым телом.

## GET /services

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/services
```

Ответ — HTTP 200.

```json
{"result": [{"serviceid": 1, "name": "audit-b6ab", "algorithm": 0, "sortorder": 0, "status": 0}]}
```

## POST /services

Поля тела запроса — [Service](fields.md#service).

Сохраняет ИТ-сервис.

Доступ — config_admin или admin.

```http
POST /api/v1/services
Content-Type: application/json

{"name": "audit-d537"}
```

Ответ — HTTP 201.

```json
{"result": {"serviceid": 3, "name": "audit-d537", "algorithm": 0, "sortorder": 0, "status": 0}}
```
