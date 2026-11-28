# Настройка OmnyMigrate

CLI миграции с Zabbix (одноразовый запуск, не сервис).

## Локально (демо)

```bash
cd Omny/OmnyMigrate
go build -o omny-migrate ./cmd/omny-migrate

# Импорт шаблонов (XML)
./omny-migrate templates -file template.xml

# Импорт конфигурации из БД Zabbix
./omny-migrate config \
  -zabbix-dsn "postgres://user:pass@localhost:5432/zabbix" \
  -omny-url "http://localhost:8080" \
  -mapping mapping.json

# Перенос истории
./omny-migrate history \
  -zabbix-dsn "postgres://user:pass@localhost:5432/zabbix" \
  -mapping mapping.json

# Сверка
./omny-migrate validate \
  -zabbix-dsn "postgres://user:pass@localhost:5432/zabbix" \
  -omny-url "http://localhost:8080"
```

## На сервере (production)

- `-zabbix-dsn` — доступ только на чтение к БД Zabbix.
- `-omny-url` — адрес `omny-server`. REST transport использует HTTP во внутренней сети; для внешнего доступа — TLS reverse proxy.
- Порядок: `config` → `history` → `validate` (см. `docs/migration-cutover.md`).
- Поддержка MySQL-БД Zabbix — в backlog (issue_02).
- Импорт XML-шаблонов также доступен через REST API (`POST /api/v1/templates/import|validate`), а не только через CLI `templates`.

```bash
docker build -f OmnyMigrate/Dockerfile -t omny-migrate .
docker run --rm omny-migrate config -zabbix-dsn "..." -omny-url "..." -mapping /tmp/mapping.json
```
