# OmnyMigrate

CLI миграции с Zabbix. Модуль: `omny.dev/migrate`.

## Команды

- `templates` — импорт XML-шаблонов Zabbix 5.x–7.x (парсер + маппинг типов, вывод JSON).
- `config` — импорт конфигурации (хосты, элементы, триггеры) из БД Zabbix (PostgreSQL) в Omny через REST API + маппинг `itemid`.
- `history` — перенос истории (`history*`/`history_uint`) с маппингом `itemid` в Omny.
- `validate` — сверка количества хостов/элементов/триггеров Omny vs Zabbix.

## Использование

```bash
go build -o omny-migrate ./cmd/omny-migrate

# Импорт шаблонов (XML)
./omny-migrate templates -file template.xml

# Импорт конфигурации из БД Zabbix
./omny-migrate config -zabbix-dsn "postgres://user:pass@host/zabbix" -omny-url "http://localhost:8080" -mapping mapping.json

# Перенос истории
./omny-migrate history -zabbix-dsn "postgres://user:pass@host/zabbix" -mapping mapping.json

# Сверка
./omny-migrate validate -zabbix-dsn "postgres://user:pass@host/zabbix" -omny-url "http://localhost:8080"
```

## Проверка

```bash
gofmt -l . && go vet ./... && go test ./...
```

## Что дальше

Поддержка MySQL-БД Zabbix, перенос трендов (`trends*`), импорт действий/медиа-типов/пользователей,
TLS/PSK (issue_04). Стратегия cut-over — `docs/migration-cutover.md`.

Статус: config/history/validate реализованы. Задача: `../OmnyDocs/task/15.task_phase6_migration.md`
