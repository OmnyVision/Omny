# Хосты, элементы, история и мониторинг

Все пути в этом разделе начинаются с `/api/v1`. В примерах списков показана максимум одна запись. Сервер может вернуть больше. Числовые ID взяты из тестовой базы. Используйте ID, полученные в своей сессии. [Авторизация, ошибки и типы полей](../docs_api.md)

## GET /history

Обязательны itemids (ID через запятую), time_from и time_till (Unix-секунды, обе границы включены). Возвращается числовая история float и unsigned; value передаётся строкой.

Доступ — любая роль с JWT.

```http
GET /api/v1/history?itemids=7&time_from=1795840031&time_till=1795840033
```

Ответ — HTTP 200.

```json
{"result": [{"itemid": 7, "clock": 1795840032, "ns": 1, "value_type": 0, "value": "42"}]}
```

## GET /history/import-info

Доступ с правами чтения. Возвращает версию контракта поштучных подтверждений и постоянный UUID установки БД. Клиент сохраняет оба значения для возобновления импорта. HTTP 404 у прежней версии сервера означает отсутствие этого контракта.

```json
{"result":{"version":1,"destination":"10684a12-3a52-4f3d-92b8-8f4ed67beede"}}
```

## GET /history/summary

Доступ с правами чтения. Обязательные параметры `itemid`, `from` и `till` задают один элемент и интервал Unix-секунд `[from,till)`. Например, `GET /api/v1/history/summary?itemid=7&from=1704067200&till=1704153600`. Ошибка параметров даёт HTTP 400. Результат для пустой истории:

```json
{"result":{"count":0,"sha256":"e3b0c44298fc1c149afbf4c8996fb92427ae41e4649b934ca495991b7852b855"}}
```

Сумма относится к числовым таблицам. Порядок строк задают тип, секунды, наносекунды и числовое значение. Каждая строка хешируется как компактный JSON-массив `[value_type,clock,ns,"value"]` с переводом строки. Float приводится к кратчайшей форме Go `FormatFloat(f,'g',-1,64)`. Дубликаты входят в сумму по отдельности.

## POST /history/import

До 1000 записей и 1 МиБ. Для каждой точки нужны itemid, value_type, строковое value и положительный clock. Для идемпотентной доставки задайте batch_id и постоянный sample_id каждой точки. Успех HTTP требует проверки каждого results[].status: stored, retry или rejected. Поле destination из import-info связывает запрос с конкретной БД. При несовпадении UUID или отсутствии batch_id для указанного destination сервер отвечает 409. imported учитывает подтверждённые ID, в том числе при повторе, rejected — количество окончательных отказов. При отсутствии batch_id и sample_id ответ содержит только imported, повтор добавляет новые строки. Если передать sample_id без batch_id, сервер вернёт 400.

Доступ — config_admin или admin.

```http
POST /api/v1/history/import
Content-Type: application/json

{"batch_id": "batch-d537", "values": [{"itemid": 7, "clock": 1795840032, "ns": 1, "value_type": 0, "value": "42", "sample_id": "measurement-d537"}]}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "batch_id": "batch-d537",
    "imported": 1,
    "rejected": 0,
    "results": [
      {
        "sample_id": "measurement-d537",
        "status": "stored"
      }
    ]
  }
}
```

## GET /hosts

Поиск q по имени, отображаемому имени и описанию без учёта регистра. Фильтры freshness (fresh, late, stale, never_received, disabled), availability (available, degraded, unavailable, unknown, disabled), problems (any или critical), missing (1 или true). limit по умолчанию 100, максимум 1000; offset ≥ 0. total считается после фильтрации до разбиения на страницы.

Доступ — любая роль с JWT.

```http
GET /api/v1/hosts
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "hostid": 3,
      "name": "audit-d537",
      "visible_name": "",
      "status": 0,
      "flags": 0,
      "description": "",
      "created_at": "2026-11-28T04:27:12.000375Z",
      "updated_at": "2026-11-28T04:27:13.230787Z",
      "last_received_at": 1795840032,
      "expected_interval": 60,
      "freshness": "fresh",
      "freshness_age": 1,
      "availability": "available",
      "received_metrics": 1,
      "expected_metrics": 3,
      "missing_metrics": 2,
      "stale_metrics": 0,
      "problem_count": 0,
      "critical_problems": 0,
      "templates": [
        "audit-d537"
      ],
      "groups": []
    }
  ],
  "total": 1
}
```

## POST /hosts

Поля тела запроса — [Host](fields.md#host).

Сохраняет хост.

Доступ — config_admin или admin.

```http
POST /api/v1/hosts
Content-Type: application/json

{"name": "audit-d537"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "hostid": 3,
    "name": "audit-d537",
    "visible_name": "",
    "status": 0,
    "flags": 0,
    "description": "",
    "created_at": "2026-11-28T04:27:12.000375Z",
    "updated_at": "2026-11-28T04:27:12.000375Z"
  }
}
```

## GET /hosts/{id}

Возвращает хост.

Доступ — любая роль с JWT.

```http
GET /api/v1/hosts/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "hostid": 3,
    "name": "audit-d537",
    "visible_name": "",
    "status": 0,
    "flags": 0,
    "description": "",
    "created_at": "2026-11-28T04:27:12.000375Z",
    "updated_at": "2026-11-28T04:27:13.230787Z"
  }
}
```

## PUT /hosts/{id}

Поля тела запроса — [Host](fields.md#host).

Обновляет хост.

Доступ — config_admin или admin.

```http
PUT /api/v1/hosts/3
Content-Type: application/json

{"name": "audit-d537"}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "hostid": 3,
    "name": "audit-d537",
    "visible_name": "",
    "status": 0,
    "flags": 0,
    "description": "",
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /hosts/{id}

Удаляет хост.

Доступ — config_admin или admin.

```http
DELETE /api/v1/hosts/3
```

Ответ — HTTP 204 с пустым телом.

## GET /items

Передайте hostid для всех элементов одного хоста. Без hostid работают limit (1–1000, по умолчанию 100) и offset (от 0).

Доступ — любая роль с JWT.

```http
GET /api/v1/items
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "itemid": 7,
      "hostid": 3,
      "name": "Value",
      "key": "audit.value",
      "type": 2,
      "value_type": 0,
      "delay": "30",
      "history": "",
      "trends": "",
      "units": "",
      "status": 0,
      "created_at": "2026-11-28T04:27:12.035089Z",
      "updated_at": "2026-11-28T04:27:13.23286Z"
    }
  ]
}
```

## POST /items

Поля тела запроса — [Item](fields.md#item).

Сохраняет элемент данных.

Доступ — config_admin или admin.

```http
POST /api/v1/items
Content-Type: application/json

{"hostid": 3, "key": "audit.value", "name": "Value", "type": 2, "value_type": 0, "delay": "30"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "itemid": 7,
    "hostid": 3,
    "name": "Value",
    "key": "audit.value",
    "type": 2,
    "value_type": 0,
    "delay": "30",
    "history": "",
    "trends": "",
    "units": "",
    "status": 0,
    "created_at": "2026-11-28T04:27:12.035089Z",
    "updated_at": "2026-11-28T04:27:12.035089Z"
  }
}
```

## GET /items/{id}

Возвращает элемент данных.

Доступ — любая роль с JWT.

```http
GET /api/v1/items/7
```

Ответ — HTTP 200.

```json
{
  "result": {
    "itemid": 7,
    "hostid": 3,
    "name": "Value",
    "key": "audit.value",
    "type": 2,
    "value_type": 0,
    "delay": "30",
    "history": "",
    "trends": "",
    "units": "",
    "status": 0,
    "created_at": "2026-11-28T04:27:12.035089Z",
    "updated_at": "2026-11-28T04:27:13.23286Z"
  }
}
```

## PUT /items/{id}

Поля тела запроса — [Item](fields.md#item).

Обновляет элемент данных.

Доступ — config_admin или admin.

```http
PUT /api/v1/items/7
Content-Type: application/json

{"hostid": 3, "key": "audit.value", "name": "Value", "type": 2, "value_type": 0, "delay": "30"}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "itemid": 7,
    "hostid": 3,
    "name": "Value",
    "key": "audit.value",
    "type": 2,
    "value_type": 0,
    "delay": "30",
    "history": "",
    "trends": "",
    "units": "",
    "status": 0,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /items/{id}

Удаляет элемент данных.

Доступ — config_admin или admin.

```http
DELETE /api/v1/items/7
```

Ответ — HTTP 204 с пустым телом.

## GET /logs

После переключения запрос через фронтенд обслуживает OmnyLogs. Строки упорядочены по `clock DESC, logid DESC`, включая записи с одинаковым временем.

Обязателен hostid > 0. Необязательны source, from, till (Unix-секунды), offset и limit (по умолчанию и максимум 20). total — число совпадений до пагинации.

Доступ — любая роль с JWT.

```http
GET /api/v1/logs?hostid=3
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "logid": 2,
      "hostid": 3,
      "source": "syslog",
      "clock": 1795840032,
      "severity": "INFO",
      "message": "test"
    }
  ],
  "total": 1
}
```

## GET /monitoring/summary

Сводка по хостам, свежести данных, доступности и открытым проблемам.

Доступ — любая роль с JWT.

```http
GET /api/v1/monitoring/summary
```

Ответ — HTTP 200.

```json
{
  "result": {
    "generated_at": 1795840033,
    "total_hosts": 1,
    "fresh_hosts": 1,
    "late_hosts": 0,
    "stale_hosts": 0,
    "never_received_hosts": 0,
    "available_hosts": 1,
    "degraded_hosts": 0,
    "unavailable_hosts": 0,
    "disabled_hosts": 0,
    "open_problems": 3,
    "last_ingest_at": 1795840032
  }
}
```

## GET /trends

Обязательны itemids (ID через запятую), time_from и time_till в Unix-секундах. clock — начало часа, num — число точек, min, avg и max — значения агрегата.

Доступ — любая роль с JWT.

```http
GET /api/v1/trends?itemids=7&time_from=0&time_till=1795840032
```

Ответ — HTTP 200.

```json
{"result": [{"itemid": 7, "clock": 1795834800, "num": 1, "min": 42, "avg": 42, "max": 42, "value_type": 0}]}
```
