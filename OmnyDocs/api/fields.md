# Поля JSON-моделей OmnyServer

Под каждой операцией справочник показывает рабочий запрос и фактическую форму ответа. Здесь перечислены типы полей, в том числе те, которые отсутствовали в тестовой записи. Пометка «может отсутствовать» относится к сериализации ответа. При создании ID новой записи, created_at, updated_at и created_by назначает сервер. Для связей используйте ID уже существующих объектов.

## Action

GET /actions/{id} отдельно возвращает conditions и operations. POST /actions сохраняет поля действия.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `actionid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `status` | целое | — |
| `esc_period` | строка | — |
| `escalation_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_by` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## ActionCondition

| Поле | Тип JSON | Примечание |
|---|---|---|
| `conditionid` | целое ≥ 0 (64 бита) | — |
| `actionid` | целое ≥ 0 (64 бита) | — |
| `conditiontype` | целое | — |
| `operator` | целое | — |
| `value` | строка | — |

## ActionOperation

| Поле | Тип JSON | Примечание |
|---|---|---|
| `operationid` | целое ≥ 0 (64 бита) | — |
| `actionid` | целое ≥ 0 (64 бита) | — |
| `operationtype` | целое | — |
| `op_type` | строка | notify, recovery |
| `mediatypeid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `userid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `send_to` | массив строка | может отсутствовать |
| `subject` | строка | — |
| `message` | строка | — |
| `close_problem` | boolean | При восстановлении проблема уже закрыта |
| `ack_problem` | boolean | Подтверждение исходной проблемы при восстановлении |
| `set_severity` | целое или null | 0–5, null сохраняет важность |

## Alert

| Поле | Тип JSON | Примечание |
|---|---|---|
| `alertid` | целое ≥ 0 (64 бита) | — |
| `eventid` | целое ≥ 0 (64 бита) | — |
| `actionid` | целое ≥ 0 (64 бита) | — |
| `mediatypeid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `userid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `escalation_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `status` | целое | 0 pending, 1 sent, 2 failed, 3 recovered |
| `retries` | целое | — |
| `next_attempt_at` | целое (64 бита) | — |
| `last_error` | строка | — |
| `sent_at` | целое (64 бита) | — |
| `dedupe_key` | строка | — |
| `idempotency_key` | строка | — |
| `subject` | строка | — |
| `message` | строка | — |
| `created_at` | строка RFC 3339 | — |

## AlertDelivery

Поле escalation_step может отсутствовать у обычной попытки или записи из старой версии.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `deliveryid` | целое ≥ 0 (64 бита) | — |
| `alertid` | целое ≥ 0 (64 бита) | — |
| `attempt` | целое | — |
| `status` | целое | — |
| `error` | строка | — |
| `sent_at` | целое (64 бита) | — |
| `escalation_step` | целое | может отсутствовать |
| `created_at` | строка RFC 3339 | — |

## AuditLogEntry

| Поле | Тип JSON | Примечание |
|---|---|---|
| `auditid` | целое ≥ 0 (64 бита) | — |
| `userid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `clock` | целое (64 бита) | — |
| `action` | строка | — |
| `resourcetype` | строка | — |
| `resourceid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `details` | строка | — |

## AutoRegRule

| Поле | Тип JSON | Примечание |
|---|---|---|
| `autoreg_hostid` | целое ≥ 0 (64 бита) | — |
| `host_metadata` | строка | — |
| `host_templateid` | целое ≥ 0 (64 бита) или null | может отсутствовать |

## Dashboard

| Поле | Тип JSON | Примечание |
|---|---|---|
| `dashboardid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `private` | целое | — |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## DiscoveredHost

| Поле | Тип JSON | Примечание |
|---|---|---|
| `dhostid` | целое ≥ 0 (64 бита) | — |
| `druleid` | целое ≥ 0 (64 бита) | — |
| `ip` | строка | — |
| `status` | целое | — |
| `lastup` | целое (64 бита) | — |
| `lastdown` | целое (64 бита) | — |

## DiscoveredObject

| Поле | Тип JSON | Примечание |
|---|---|---|
| `id` | целое ≥ 0 (64 бита) | — |
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `discovery_key` | строка | — |
| `macro_values` | объект со строковыми значениями | — |
| `generation` | целое | — |
| `first_seen` | строка RFC 3339 | — |
| `last_seen` | строка RFC 3339 | — |
| `state` | строка | active, stale, removed |

## DiscoveryRule

| Поле | Тип JSON | Примечание |
|---|---|---|
| `druleid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `iprange` | строка | — |
| `delay` | строка | — |
| `status` | целое | — |

## EffectiveConfig

| Поле | Тип JSON | Примечание |
|---|---|---|
| `templateid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `parents` | массив строка | — |
| `macros` | массив EffectiveMacro | — |
| `items` | массив Item | — |
| `triggers` | массив Trigger | — |

## EffectiveMacro

| Поле | Тип JSON | Примечание |
|---|---|---|
| `macro` | строка | — |
| `value` | строка | — |
| `origin` | строка | имя шаблона, откуда пришло значение |

## Escalation

| Поле | Тип JSON | Примечание |
|---|---|---|
| `escalationid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `status` | целое | — |
| `repeat_interval` | целое | сек, повтор последнего шага |
| `created_by` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## EscalationStep

| Поле | Тип JSON | Примечание |
|---|---|---|
| `stepid` | целое ≥ 0 (64 бита) | — |
| `escalationid` | целое ≥ 0 (64 бита) | — |
| `step` | целое | — |
| `delay` | строка | — |
| `delay_seconds` | целое | — |
| `operationtype` | целое | — |
| `mediatypeid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `userid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `send_to` | массив строка | может отсутствовать |
| `severity` | целое или null | может отсутствовать |
| `subject` | строка | — |
| `message` | строка | — |

## Event

| Поле | Тип JSON | Примечание |
|---|---|---|
| `eventid` | целое ≥ 0 (64 бита) | — |
| `source` | целое | — |
| `object` | целое | — |
| `objectid` | целое ≥ 0 (64 бита) | — |
| `clock` | целое (64 бита) | — |
| `value` | целое | — |
| `name` | строка | — |
| `severity` | целое | — |

## EventCorrelation

| Поле | Тип JSON | Примечание |
|---|---|---|
| `correlationid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `conditions` | объект JSON | — |
| `operations` | объект JSON | — |
| `group_by` | строка | tag, host, trigger |
| `group_key` | строка | — |
| `action` | строка | link, suppress |
| `status` | целое | — |
| `created_by` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## EventCorrelationLink

| Поле | Тип JSON | Примечание |
|---|---|---|
| `linkid` | целое ≥ 0 (64 бита) | — |
| `correlationid` | целое ≥ 0 (64 бита) | — |
| `root_eventid` | целое ≥ 0 (64 бита) | — |
| `child_eventid` | целое ≥ 0 (64 бита) | — |
| `created_at` | строка RFC 3339 | — |

## EventSuppression

active_until — Unix-секунды окончания. Фильтры host_id, item_id, trigger_id, tag_key и tag_value уточняют область подавления.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `suppressionid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `conditions` | объект JSON | — |
| `item_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `host_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `trigger_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `tag_key` | строка или null | может отсутствовать |
| `tag_value` | строка или null | может отсутствовать |
| `active_until` | целое (64 бита) | — |
| `status` | целое | — |
| `created_by` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## FleetSummary

| Поле | Тип JSON | Примечание |
|---|---|---|
| `generated_at` | целое (64 бита) | — |
| `total_hosts` | целое | — |
| `fresh_hosts` | целое | — |
| `late_hosts` | целое | — |
| `stale_hosts` | целое | — |
| `never_received_hosts` | целое | — |
| `available_hosts` | целое | — |
| `degraded_hosts` | целое | — |
| `unavailable_hosts` | целое | — |
| `disabled_hosts` | целое | — |
| `open_problems` | целое | — |
| `last_ingest_at` | целое (64 бита) | — |

## HistoryValue

clock — положительные Unix-секунды. value передаётся строкой даже для числовых типов. ns задаёт наносекунды внутри секунды. Для пакетного импорта дополнительно поддерживается sample_id.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `timestamp` | целое (64 бита) | может отсутствовать |
| `itemid` | целое ≥ 0 (64 бита) | — |
| `clock` | целое (64 бита) | секунды эпохи Unix |
| `ns` | целое (64 бита) | — |
| `value_type` | целое | — |
| `value` | строка | — |
| `logeventid` | целое | может отсутствовать |
| `severity` | целое | может отсутствовать |
| `source` | строка | может отсутствовать |

## Host

При записи сохраняются name, visible_name, status, flags и description. Поле proxyid читается из БД. Для назначения отдельного элемента прокси используется Item.proxy_id.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `hostid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `visible_name` | строка | — |
| `status` | целое | 0 — под наблюдением, 1 — не под наблюдением |
| `flags` | целое | — |
| `description` | строка | — |
| `proxyid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## HostListItem

Включает все поля Host. Остальные поля вычисляются при чтении списка.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `last_received_at` | целое (64 бита) | — |
| `expected_interval` | целое (64 бита) | — |
| `freshness` | строка | — |
| `freshness_age` | целое (64 бита) | — |
| `availability` | строка | — |
| `received_metrics` | целое | — |
| `expected_metrics` | целое | — |
| `missing_metrics` | целое | — |
| `stale_metrics` | целое | — |
| `problem_count` | целое | — |
| `critical_problems` | целое | — |
| `templates` | массив строка | — |
| `groups` | массив строка | — |

## Item

Задайте hostid для элемента хоста либо template_id для шаблонного элемента. name — отображаемое имя, key уникален в пределах хоста. params и headers — JSON-объекты. delay, history и trends задаются строками.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `itemid` | целое ≥ 0 (64 бита) | — |
| `hostid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `key` | строка | — |
| `type` | целое | тип элемента (agent, SNMP, HTTP, ...) |
| `value_type` | целое | тип значения (float/uint/str/text/log) |
| `delay` | строка | — |
| `history` | строка | — |
| `trends` | строка | — |
| `units` | строка | — |
| `status` | целое | 0 — включён, 1 — отключён |
| `params` | объект JSON | может отсутствовать |
| `headers` | объект JSON | может отсутствовать |
| `auth_ref` | строка | может отсутствовать |
| `timeout` | целое | может отсутствовать |
| `retries` | целое | может отсутствовать |
| `proxy_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `master_item_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `security_profile_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `template_id` | целое ≥ 0 (64 бита) или null | шаблон-владелец (template item), может отсутствовать |
| `origin` | строка | имя шаблона, откуда пришёл элемент (effective config), может отсутствовать |
| `preprocessing` | массив PreprocessingStep | цепочка предобработки значения, может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## ItemPrototype

Макросы вроде {#NAME} в name и key подставляются из результата обнаружения.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `prototypeid` | целое ≥ 0 (64 бита) | — |
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `key` | строка | — |
| `type` | целое | — |
| `value_type` | целое | — |
| `delay` | строка | — |
| `units` | строка | — |
| `history` | строка | — |
| `trends` | строка | — |

## LLDFilter

| Поле | Тип JSON | Примечание |
|---|---|---|
| `filterid` | целое ≥ 0 (64 бита) | — |
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `macro` | строка | — |
| `operator` | строка | matches, not_matches, exists, not_exists |
| `pattern` | строка | — |

## LLDOverride

| Поле | Тип JSON | Примечание |
|---|---|---|
| `overrideid` | целое ≥ 0 (64 бита) | — |
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `condition` | объект JSON | — |
| `operation` | объект JSON | — |

## LLDRule

| Поле | Тип JSON | Примечание |
|---|---|---|
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `hostid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `key` | строка | — |
| `type` | целое | — |
| `delay` | строка | — |
| `status` | целое | — |
| `grace_period` | целое | секунды |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## LLDRun

| Поле | Тип JSON | Примечание |
|---|---|---|
| `runid` | целое ≥ 0 (64 бита) | — |
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `created` | целое | — |
| `updated` | целое | — |
| `stale` | целое | — |
| `removed` | целое | — |
| `started_at` | строка RFC 3339 | — |
| `finished_at` | строка RFC 3339 или null | может отсутствовать |

## LogEntry

Возвращается при чтении журналов ВМ. source обозначает поток, например syslog.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `logid` | целое ≥ 0 (64 бита) | может отсутствовать |
| `hostid` | целое ≥ 0 (64 бита) | — |
| `source` | строка | — |
| `clock` | целое (64 бита) | — |
| `ns` | целое (64 бита) | может отсутствовать |
| `severity` | строка | — |
| `message` | строка | — |

## MaintenanceWindow

active_since и active_till — Unix-секунды. timeperiodid ссылается на период.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `maintenanceid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `active_since` | целое (64 бита) | — |
| `active_till` | целое (64 бита) | — |
| `timeperiodid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `status` | целое | — |
| `created_by` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## MediaType

config зависит от type. Для webhook используется url. status=1 выключает медиа-тип.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `mediatypeid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `type` | строка | webhook, smtp, script |
| `config` | объект JSON | — |
| `status` | целое | — |
| `created_by` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## NotificationTemplate

| Поле | Тип JSON | Примечание |
|---|---|---|
| `templateid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `mediatypeid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `subject` | строка | — |
| `body` | строка | — |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## PreprocessingStep

| Поле | Тип JSON | Примечание |
|---|---|---|
| `type` | целое | — |
| `params` | строка | — |

## Problem

| Поле | Тип JSON | Примечание |
|---|---|---|
| `eventid` | целое ≥ 0 (64 бита) | — |
| `objectid` | целое ≥ 0 (64 бита) | идентификатор триггера |
| `clock` | целое (64 бита) | — |
| `severity` | целое | — |
| `name` | строка | — |
| `acknowledged` | целое | — |
| `r_eventid` | целое ≥ 0 (64 бита) или null | может отсутствовать |

## RetentionBinding

scope_id задаёт объект в области scope_type. Для global область охватывает все элементы.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `bindingid` | целое ≥ 0 (64 бита) | — |
| `policyid` | целое ≥ 0 (64 бита) | — |
| `scope_type` | строка | global, group, item |
| `scope_id` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `created_at` | строка RFC 3339 | — |

## RetentionPolicy

| Поле | Тип JSON | Примечание |
|---|---|---|
| `policyid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `history_days` | целое | — |
| `trends_days` | целое | — |
| `compression_days` | целое или null | может отсутствовать |
| `downsample_enabled` | boolean | — |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## Service

| Поле | Тип JSON | Примечание |
|---|---|---|
| `serviceid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `parentid` | целое ≥ 0 (64 бита) или null | может отсутствовать |
| `algorithm` | целое | — |
| `sortorder` | целое | — |
| `status` | целое | — |

## Template

| Поле | Тип JSON | Примечание |
|---|---|---|
| `templateid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `description` | строка | — |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## TemplateLink

| Поле | Тип JSON | Примечание |
|---|---|---|
| `linkid` | целое ≥ 0 (64 бита) | — |
| `templateid` | целое ≥ 0 (64 бита) | — |
| `parent_templateid` | целое ≥ 0 (64 бита) | — |

## TemplateMacro

| Поле | Тип JSON | Примечание |
|---|---|---|
| `templatemacroid` | целое ≥ 0 (64 бита) | — |
| `templateid` | целое ≥ 0 (64 бита) | — |
| `macro` | строка | — |
| `value` | строка | — |

## TemplateVersion

Поле version — номер внутри шаблона. versionid — идентификатор строки. Для publish и rollback в URL используется version.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `versionid` | целое ≥ 0 (64 бита) | — |
| `templateid` | целое ≥ 0 (64 бита) | — |
| `version` | целое | — |
| `status` | строка | draft, published, archived |
| `config` | объект JSON | — |
| `created_at` | строка RFC 3339 | — |

## TimePeriod

config — объект расписания.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `timeperiodid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `config` | объект JSON | — |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## TimePeriodEntry

| Поле | Тип JSON | Примечание |
|---|---|---|
| `day_of_week` | целое | -1 = все дни, 0=Вс .. 6=Сб |
| `start` | строка | "09:00" |
| `end` | строка | "18:00" |

## Trend

| Поле | Тип JSON | Примечание |
|---|---|---|
| `itemid` | целое ≥ 0 (64 бита) | — |
| `clock` | целое (64 бита) | часовая корзина (секунды эпохи) |
| `num` | целое | — |
| `min` | число | — |
| `avg` | число | — |
| `max` | число | — |
| `value_type` | целое | 0 — float, 3 — unsigned |

## Trigger

| Поле | Тип JSON | Примечание |
|---|---|---|
| `triggerid` | целое ≥ 0 (64 бита) | — |
| `description` | строка | — |
| `expression` | строка | — |
| `priority` | целое | — |
| `status` | целое | — |
| `url` | строка | — |
| `template_id` | целое ≥ 0 (64 бита) или null | шаблон-владелец (template trigger), может отсутствовать |
| `tags` | объект со строковыми значениями | теги (для корреляции событий), может отсутствовать |
| `created_at` | строка RFC 3339 | — |
| `updated_at` | строка RFC 3339 | — |

## TriggerPrototype

| Поле | Тип JSON | Примечание |
|---|---|---|
| `prototypeid` | целое ≥ 0 (64 бита) | — |
| `lld_ruleid` | целое ≥ 0 (64 бита) | — |
| `name` | строка | — |
| `expression` | строка | — |
| `priority` | целое | — |

## User

При создании передайте username, password и role. password — строка только на входе; идентификатор и status назначает сервер.

| Поле | Тип JSON | Примечание |
|---|---|---|
| `userid` | целое ≥ 0 (64 бита) | — |
| `username` | строка | — |
| `password` | строка | пароль открытым текстом в JSON запроса входа или создания. В ответе поле опускается |
| `role` | строка | — |
| `status` | целое | — |

## UserMedia

| Поле | Тип JSON | Примечание |
|---|---|---|
| `usermediaid` | целое ≥ 0 (64 бита) | — |
| `userid` | целое ≥ 0 (64 бита) | — |
| `mediatypeid` | целое ≥ 0 (64 бита) | — |
| `sendto` | строка | — |
| `active` | целое | — |
| `severity` | целое | — |
| `period` | строка | — |

## Widget

| Поле | Тип JSON | Примечание |
|---|---|---|
| `widgetid` | целое ≥ 0 (64 бита) | — |
| `dashboardid` | целое ≥ 0 (64 бита) | — |
| `type` | строка | — |
| `name` | строка | — |
| `config` | объект JSON | — |
