# Issue 03: LLD и импорт XML-шаблонов

Сервисы: **OmnyServer**, **OmnyMigrate**.

## Статус

**Реализовано полностью.**

## Low-level discovery (LLD)

- `OmnyServer/internal/lld` — pipeline: discovery item → JSON → макросы `{#MACRO}` →
  фильтры (`matches`/`not_matches`/`exists`/`not_exists`) → overrides → материализация →
  grace period.
- Таблицы `lld_rule`, `item_prototypes`, `trigger_prototypes`, `lld_filters`,
  `lld_overrides`, `discovered_objects`, `lld_runs` (миграции `00020`/`00021`).
- Идемпотентность: `discovery_key = hash(macro_values)`.
- API: `/lld/rules`, `/lld/rules/{id}`, `/lld/rules/{id}/run`, `/lld/rules/{id}/runs`,
  `/lld/rules/{id}/item-prototypes|trigger-prototypes|filters|overrides`, `/discovered-objects`.
- UI: страница Discovery.

## Импорт XML-шаблонов Zabbix 5.x–7.x

- Общий пакет `omny.dev/pkg/zabbix` — парсер XML + IR + `UnsupportedFeature` +
  `CompatibilityReport` + `BuildIR`.
- API: `POST /api/v1/templates/validate` (dry-run), `POST /api/v1/templates/import`
  (транзакционный идемпотентный), `GET /api/v1/templates/{id}/compatibility`.
- Store: `ImportTemplate` + таблица `template_import_reports` (миграция `00024`).
- `OmnyMigrate/internal/zabbix` переиспользует общий пакет.

## Наследование шаблонов

- `template_links` + `template_macros` + `template_versions` (миграции `00011`/`00016`).
- Resolver `OmnyServer/internal/template` — DFS с защитой от циклов, merge parent→child,
  `EffectiveConfig` с `origin`, раскрытие `{$MACRO}`.
- API: `/templates/{id}/effective`, `/templates/{id}/versions`, `/templates/{id}/macros`,
  `/templates/{id}/links`.
