# Шаблоны, обнаружение и LLD

Все пути в этом разделе начинаются с `/api/v1`. В примерах списков показана максимум одна запись. Сервер может вернуть больше. Числовые ID взяты из тестовой базы. Используйте ID, полученные в своей сессии. [Авторизация, ошибки и типы полей](../docs_api.md)

## GET /autoreg

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/autoreg
```

Ответ — HTTP 200.

```json
{"result": [{"autoreg_hostid": 1, "host_metadata": "audit-b6ab"}]}
```

## POST /autoreg

Поля тела запроса — [AutoRegRule](fields.md#autoregrule).

Сохраняет правило авторегистрации.

Доступ — config_admin или admin.

```http
POST /api/v1/autoreg
Content-Type: application/json

{"host_metadata": "audit-d537"}
```

Ответ — HTTP 201.

```json
{"result": {"autoreg_hostid": 3, "host_metadata": "audit-d537"}}
```

## GET /discovered-objects

Обязателен query-параметр lld_ruleid с числовым ID правила.

Доступ — любая роль с JWT.

```http
GET /api/v1/discovered-objects?lld_ruleid=3
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "id": 3,
      "lld_ruleid": 3,
      "discovery_key": "b590b60d4d318583ce1c22276988504ead8f380bb215aa03677336bf9a5a3ab0",
      "macro_values": {
        "{#NAME}": "disk"
      },
      "generation": 0,
      "first_seen": "2026-11-28T04:27:13.264124Z",
      "last_seen": "2026-11-28T04:27:13.264124Z",
      "state": "active"
    }
  ]
}
```

## GET /discoveredhosts

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/discoveredhosts
```

Ответ — HTTP 200.

```json
{"result": [{"dhostid": 1, "druleid": 2, "ip": "127.0.0.1", "status": 0, "lastup": 0, "lastdown": 0}]}
```

## GET /discoveryrules

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/discoveryrules
```

Ответ — HTTP 200.

```json
{"result": [{"druleid": 1, "name": "audit-b6ab", "iprange": "127.0.0.1", "delay": "1h", "status": 1}]}
```

## POST /discoveryrules

Поля тела запроса — [DiscoveryRule](fields.md#discoveryrule).

Сохраняет правило сетевого обнаружения.

Доступ — config_admin или admin.

```http
POST /api/v1/discoveryrules
Content-Type: application/json

{"name": "audit-d537", "iprange": "127.0.0.1", "delay": "1h", "status": 1}
```

Ответ — HTTP 201.

```json
{"result": {"druleid": 3, "name": "audit-d537", "iprange": "127.0.0.1", "delay": "1h", "status": 1}}
```

## GET /hosts/{id}/templates

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/hosts/3/templates
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "templateid": 7,
      "name": "audit-d537",
      "description": "",
      "created_at": "2026-11-28T04:27:12.002984Z",
      "updated_at": "2026-11-28T04:27:12.002984Z"
    }
  ]
}
```

## POST /hosts/{id}/templates

Связывает шаблон с хостом. materialized — количество материализованных элементов; повторная привязка может вернуть 0.

Доступ — config_admin или admin.

```http
POST /api/v1/hosts/3/templates
Content-Type: application/json

{"templateid": 7}
```

Ответ — HTTP 200.

```json
{"result": {"hostid": 3, "materialized": 0, "templateid": 7}}
```

## DELETE /hosts/{id}/templates/{templateid}

Удаляет связь и материализованные элементы этого шаблона с хоста.

Доступ — config_admin или admin.

```http
DELETE /api/v1/hosts/3/templates/7
```

Ответ — HTTP 204 с пустым телом.

## GET /lld/rules

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "lld_ruleid": 3,
      "hostid": 3,
      "name": "Discovery",
      "key": "audit.lld",
      "type": 0,
      "delay": "30",
      "status": 1,
      "grace_period": 0,
      "created_at": "2026-11-28T04:27:12.039945Z",
      "updated_at": "2026-11-28T04:27:13.234618Z"
    }
  ]
}
```

## POST /lld/rules

Поля тела запроса — [LLDRule](fields.md#lldrule).

Сохраняет правило LLD.

Доступ — config_admin или admin.

```http
POST /api/v1/lld/rules
Content-Type: application/json

{"hostid": 3, "key": "audit.lld", "name": "Discovery", "delay": "30", "status": 1}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "lld_ruleid": 3,
    "hostid": 3,
    "name": "Discovery",
    "key": "audit.lld",
    "type": 0,
    "delay": "30",
    "status": 1,
    "grace_period": 1800,
    "created_at": "2026-11-28T04:27:12.039945Z",
    "updated_at": "2026-11-28T04:27:12.039945Z"
  }
}
```

## GET /lld/rules/{id}

Возвращает правило LLD.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules/3
```

Ответ — HTTP 200.

```json
{
  "result": {
    "lld_ruleid": 3,
    "hostid": 3,
    "name": "Discovery",
    "key": "audit.lld",
    "type": 0,
    "delay": "30",
    "status": 1,
    "grace_period": 0,
    "created_at": "2026-11-28T04:27:12.039945Z",
    "updated_at": "2026-11-28T04:27:13.234618Z"
  }
}
```

## PUT /lld/rules/{id}

Поля тела запроса — [LLDRule](fields.md#lldrule).

Обновляет правило LLD.

Доступ — config_admin или admin.

```http
PUT /api/v1/lld/rules/3
Content-Type: application/json

{"hostid": 3, "key": "audit.lld", "name": "Discovery", "delay": "30", "status": 1}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "lld_ruleid": 3,
    "hostid": 3,
    "name": "Discovery",
    "key": "audit.lld",
    "type": 0,
    "delay": "30",
    "status": 1,
    "grace_period": 0,
    "created_at": "0001-01-01T00:00:00Z",
    "updated_at": "0001-01-01T00:00:00Z"
  }
}
```

## DELETE /lld/rules/{id}

Удаляет правило LLD.

Доступ — config_admin или admin.

```http
DELETE /api/v1/lld/rules/3
```

Ответ — HTTP 204 с пустым телом.

## GET /lld/rules/{id}/filters

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules/3/filters
```

Ответ — HTTP 200.

```json
{"result": [{"filterid": 3, "lld_ruleid": 3, "macro": "{#NAME}", "operator": "exists", "pattern": ""}]}
```

## POST /lld/rules/{id}/filters

Поля тела запроса — [LLDFilter](fields.md#lldfilter).

Сохраняет фильтр LLD.

Доступ — config_admin или admin.

```http
POST /api/v1/lld/rules/3/filters
Content-Type: application/json

{"macro": "{#NAME}", "operator": "exists"}
```

Ответ — HTTP 201.

```json
{"result": {"filterid": 3, "lld_ruleid": 3, "macro": "{#NAME}", "operator": "exists", "pattern": ""}}
```

## GET /lld/rules/{id}/item-prototypes

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules/3/item-prototypes
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "prototypeid": 3,
      "lld_ruleid": 3,
      "name": "Disk {#NAME}",
      "key": "disk[{#NAME}]",
      "type": 0,
      "value_type": 0,
      "delay": "30",
      "units": "",
      "history": "7d",
      "trends": "30d"
    }
  ]
}
```

## POST /lld/rules/{id}/item-prototypes

Поля тела запроса — [ItemPrototype](fields.md#itemprototype).

Сохраняет прототип элемента.

Доступ — config_admin или admin.

```http
POST /api/v1/lld/rules/3/item-prototypes
Content-Type: application/json

{"name": "Disk {#NAME}", "key": "disk[{#NAME}]", "delay": "30", "history": "7d", "trends": "30d"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "prototypeid": 3,
    "lld_ruleid": 3,
    "name": "Disk {#NAME}",
    "key": "disk[{#NAME}]",
    "type": 0,
    "value_type": 0,
    "delay": "30",
    "units": "",
    "history": "7d",
    "trends": "30d"
  }
}
```

## GET /lld/rules/{id}/overrides

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules/3/overrides
```

Ответ — HTTP 200.

```json
{"result": [{"overrideid": 3, "lld_ruleid": 3, "condition": {}, "operation": {}}]}
```

## POST /lld/rules/{id}/overrides

Поля тела запроса — [LLDOverride](fields.md#lldoverride).

Сохраняет переопределение LLD.

Доступ — config_admin или admin.

```http
POST /api/v1/lld/rules/3/overrides
Content-Type: application/json

{"condition": {}, "operation": {}}
```

Ответ — HTTP 201.

```json
{"result": {"overrideid": 3, "lld_ruleid": 3, "condition": {}, "operation": {}}}
```

## POST /lld/rules/{id}/run

Читает последнее значение discovery-элемента на хосте правила. Для воспроизведения создайте текстовый элемент с таким же key и запишите JSON с макросами LLD. Счётчики Created, Updated, Stale и Removed чувствительны к регистру.

Доступ — config_admin или admin.

```http
POST /api/v1/lld/rules/3/run
```

Ответ — HTTP 200.

```json
{"result": {"Created": 1, "Updated": 0, "Stale": 0, "Removed": 0}}
```

## GET /lld/rules/{id}/runs

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules/3/runs
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "runid": 3,
      "lld_ruleid": 3,
      "created": 1,
      "updated": 0,
      "stale": 0,
      "removed": 0,
      "started_at": "2026-11-28T04:27:13.265728Z"
    }
  ]
}
```

## GET /lld/rules/{id}/trigger-prototypes

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/lld/rules/3/trigger-prototypes
```

Ответ — HTTP 200.

```json
{"result": [{"prototypeid": 3, "lld_ruleid": 3, "name": "Trigger {#NAME}", "expression": "1=1", "priority": 0}]}
```

## POST /lld/rules/{id}/trigger-prototypes

Поля тела запроса — [TriggerPrototype](fields.md#triggerprototype).

Сохраняет прототип триггера.

Доступ — config_admin или admin.

```http
POST /api/v1/lld/rules/3/trigger-prototypes
Content-Type: application/json

{"name": "Trigger {#NAME}", "expression": "1=1"}
```

Ответ — HTTP 201.

```json
{"result": {"prototypeid": 3, "lld_ruleid": 3, "name": "Trigger {#NAME}", "expression": "1=1", "priority": 0}}
```

## GET /templates

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/templates
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "templateid": 2,
      "name": "parent-b6ab",
      "description": "",
      "created_at": "2026-11-28T04:24:08.100142Z",
      "updated_at": "2026-11-28T04:24:08.100142Z"
    }
  ]
}
```

## POST /templates

Поля тела запроса — [Template](fields.md#template).

Сохраняет шаблон.

Доступ — config_admin или admin.

```http
POST /api/v1/templates
Content-Type: application/json

{"name": "audit-d537"}
```

Ответ — HTTP 201.

```json
{
  "result": {
    "templateid": 7,
    "name": "audit-d537",
    "description": "",
    "created_at": "2026-11-28T04:27:12.002984Z",
    "updated_at": "2026-11-28T04:27:12.002984Z"
  }
}
```

## POST /templates/import

xml — полный XML экспорта Zabbix строкой внутри JSON. При dry_run=true вернётся только report. При записи imported содержит результаты по шаблонам, включая число созданных и пропущенных объектов.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/import
Content-Type: application/json

{"xml": "<zabbix_export><version>7.0</version><templates><template><template>import-d537</template><name>import-d537</name></template></templates></zabbix_export>"}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "imported": [
      {
        "templateid": 9,
        "created": true,
        "items_created": 0,
        "items_skipped": 0,
        "triggers_created": 0,
        "triggers_skipped": 0,
        "macros_set": 0
      }
    ],
    "report": {
      "version": "7.0",
      "templates": [
        {
          "name": "import-d537",
          "items": 0,
          "triggers": 0,
          "discovery_rules": 0,
          "macros": 0
        }
      ],
      "supported": 0,
      "unsupported": null
    }
  }
}
```

## POST /templates/validate

Разбирает XML и строит отчёт совместимости без записи шаблонов.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/validate
Content-Type: application/json

{"xml": "<zabbix_export><version>7.0</version><templates><template><template>import-d537</template><name>import-d537</name></template></templates></zabbix_export>"}
```

Ответ — HTTP 200.

```json
{
  "result": {
    "report": {
      "version": "7.0",
      "templates": [
        {
          "name": "import-d537",
          "items": 0,
          "triggers": 0,
          "discovery_rules": 0,
          "macros": 0
        }
      ],
      "supported": 0,
      "unsupported": null
    }
  }
}
```

## DELETE /templates/{id}

Удаляет шаблон.

Доступ — config_admin или admin.

```http
DELETE /api/v1/templates/7
```

Ответ — HTTP 204 с пустым телом.

## GET /templates/{id}/compatibility

Возвращает сохранённый при импорте отчёт. Используйте templateid из imported; для вручную созданного шаблона отчёт может отсутствовать.

Доступ — любая роль с JWT.

```http
GET /api/v1/templates/9/compatibility
```

Ответ — HTTP 200.

```json
{
  "result": {
    "supported": 0,
    "templates": [
      {
        "discovery_rules": 0,
        "items": 0,
        "macros": 0,
        "name": "import-d537",
        "triggers": 0
      }
    ],
    "unsupported": null,
    "version": "7.0"
  }
}
```

## GET /templates/{id}/effective

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/templates/7/effective
```

Ответ — HTTP 200.

```json
{
  "result": {
    "templateid": 7,
    "name": "audit-d537",
    "parents": [
      "parent-d537"
    ],
    "macros": [
      {
        "macro": "{$X}",
        "value": "42",
        "origin": "audit-d537"
      }
    ],
    "items": [],
    "triggers": []
  }
}
```

## POST /templates/{id}/links

parent_templateid — другой существующий шаблон. Собственный ID и 0 возвращают 400.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/7/links
Content-Type: application/json

{"parent_templateid": 8}
```

Ответ — HTTP 200.

```json
{"result": {"parent_templateid": 8, "templateid": 7}}
```

## DELETE /templates/{id}/links/{parentid}

Удаляет связь наследования.

Доступ — config_admin или admin.

```http
DELETE /api/v1/templates/7/links/8
```

Ответ — HTTP 204 с пустым телом.

## GET /templates/{id}/macros

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/templates/7/macros
```

Ответ — HTTP 200.

```json
{"result": [{"templatemacroid": 3, "templateid": 7, "macro": "{$X}", "value": "42"}]}
```

## POST /templates/{id}/macros

Сохраняет макрос шаблона.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/7/macros
Content-Type: application/json

{"macro": "{$X}", "value": "42"}
```

Ответ — HTTP 200.

```json
{"result": {"macro": "{$X}", "templateid": 7, "value": "42"}}
```

## GET /templates/{id}/versions

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/templates/7/versions
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "versionid": 3,
      "templateid": 7,
      "version": 1,
      "status": "published",
      "config": {
        "items": [],
        "macros": [
          {
            "macro": "{$X}",
            "origin": "audit-d537",
            "value": "42"
          }
        ],
        "triggers": []
      },
      "created_at": "2026-11-28T04:27:13.253957Z"
    }
  ]
}
```

## POST /templates/{id}/versions

Создаёт новый draft со снимком эффективных макросов, элементов и триггеров. Номер версии назначает сервер.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/7/versions
```

Ответ — HTTP 201.

```json
{
  "result": {
    "versionid": 3,
    "templateid": 7,
    "version": 1,
    "status": "draft",
    "config": {
      "items": [],
      "macros": [
        {
          "macro": "{$X}",
          "value": "42",
          "origin": "audit-d537"
        }
      ],
      "triggers": []
    },
    "created_at": "2026-11-28T04:27:13.253957Z"
  }
}
```

## POST /templates/{id}/versions/{v}/publish

Параметр v — номер версии внутри шаблона. Выбранная версия становится published, остальные архивируются.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/7/versions/1/publish
```

Ответ — HTTP 200.

```json
{"result": {"status": "published", "templateid": 7, "version": 1}}
```

## POST /templates/{id}/versions/{v}/rollback

Повторно публикует указанную версию и архивирует остальные. Ответ содержит выбранный номер и статус.

Доступ — config_admin или admin.

```http
POST /api/v1/templates/7/versions/1/rollback
```

Ответ — HTTP 200.

```json
{"result": {"status": "published", "templateid": 7, "version": 1}}
```
