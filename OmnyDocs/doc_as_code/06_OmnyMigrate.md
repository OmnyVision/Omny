# OmnyMigrate — структура кода

Модуль: `omny.dev/migrate`. Миграция с Zabbix.

## Каталоги

```
OmnyMigrate/
├── cmd/omny-migrate/main.go     # CLI (templates/config/history/validate)
├── internal/
│   ├── omny/                    # REST-клиент Omny API
│   └── zabbix/
│       ├── xml.go               # re-export типов из omny.dev/pkg/zabbix
│       ├── mapping.go           # re-export маппинга + Mapped/Map
│       └── db.go                # чтение БД Zabbix (pgx)
├── docs/migration-cutover.md    # стратегия перехода
└── Dockerfile
```

## Команды

| Команда | Описание |
|---------|----------|
| `templates` | парсинг XML-шаблонов → JSON |
| `config` | импорт хостов/элементов/триггеров из БД Zabbix |
| `history` | перенос истории с маппингом itemid |
| `validate` | сверка Omny vs Zabbix |

## Маппинг типов

- Item: `ZABBIX_PASSIVE`→0, `SNMP*`→1, `TRAP`→2, `SIMPLE`→3, `INTERNAL`→5, `ZABBIX_ACTIVE`→7, `CALCULATED`→15, `AGGREGATE`→16, `DEPENDENT`→18, `HTTPAGENT`→19.
- Value: `FLOAT`→0, `CHARACTER`→1, `LOG`→2, `UNSIGNED`→3, `TEXT`→4.
- Priority: `NOT_CLASSIFIED`→0, `INFO`→1, `WARNING`→2, `AVERAGE`→3, `HIGH`→4, `DISASTER`→5.
- Preprocessing: `MULTIPLIER`→0, `JSONPATH`→1, `XML_XPATH`→2, `TRIM`→3, `REGEX`→4, `DELTA_VALUE`→5, `DELTA_SPEED`→6, `JAVASCRIPT`→7, `PROMETHEUS_PATTERN`→8, `THROTTLING`→9, `VALIDATE_*`→10.

> Парсинг XML и маппинг переиспользуются из общего пакета `omny.dev/pkg/zabbix`
> (re-export в `internal/zabbix`); `Map` — свободная функция.
