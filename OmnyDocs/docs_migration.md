# Omny — Миграция с Zabbix

Инструменты перехода с Zabbix на Omny: совместимость с агентами + `omny-migrate`.

---

## 1. Совместимость с агентами (бесшовная)

Существующие `zabbix_agent`/`zabbix_agent2` работают с Omny без переустановки:

- **пассивные** — меняем `Server` на адрес Omny;
- **активные** — меняем `ServerActive` на `omny-server:10051`;
- **`zabbix_sender`** — перенаправляем на `omny-server:10051`.

См. [docs_agent_protocol.md](docs_agent_protocol.md).

---

## 2. Инструмент `omny-migrate`

CLI для миграции конфигурации и данных.

| Команда | Назначение | Статус |
|---------|-----------|--------|
| `templates` | Парсинг XML-шаблонов Zabbix 5.x–7.x (JSON-вывод) | реализовано |
| `config` | Импорт хостов/элементов/триггеров из БД Zabbix (PostgreSQL) | реализовано |
| `history` | Перенос истории с маппингом `itemid` | реализовано |
| `validate` | Сверка полей конфигурации и значений истории по checkpoint | реализовано |

Пример:

```bash
omny-migrate config -zabbix-dsn "postgres://..." -omny-url "http://localhost:8080" -mapping mapping.json
omny-migrate history -zabbix-dsn "postgres://..." -mapping mapping.json -checkpoint job.json
omny-migrate validate -zabbix-dsn "postgres://..." -mapping mapping.json -checkpoint job.json
```

---

Для защищённого REST API задайте `--token-file` или `OMNY_TOKEN`. Для перезапуска сохраните каталог задания со снимком, отчётом и checkpoint. [Контракт CLI и восстановление](../OmnyMigrate/README.md)

## 3. Маппинг объектов

| Zabbix | Omny |
|--------|------|
| `hosts` | `hosts` |
| `items` | `items` (ключи и типы совпадают) |
| `triggers` | `triggers` (выражения совместимы) |

## 3.1 XML import (шаблоны)

Импорт XML-шаблонов Zabbix через REST API с отчётом о совместимости:

- `POST /api/v1/templates/validate` — dry-run, возвращает отчёт (supported/unsupported);
- `POST /api/v1/templates/import` — транзакционный идемпотентный импорт (по name/key/description);
- `GET /api/v1/templates/{id}/compatibility` — сохранённый отчёт по шаблону.

Парсинг и маппинг (IR + `UnsupportedFeature` + `CompatibilityReport`) — в общем пакете
`omny.dev/pkg/zabbix`, переиспользуемом `omny-migrate` и `omny-server`. Неподдерживаемые
типы элементов/шагов предобработки маркируются (`error` → skipped, `warning` → fallback).

---

## 4. Стратегия cut-over

1. **Параллельный запуск** — Omny рядом с Zabbix.
2. **Перенос конфигурации** — `omny-migrate config`.
3. **Перенаправление агентов** — по группам.
4. **Валидация** — `omny-migrate validate`.
5. **Отключение Zabbix**.

Подробнее — [doc_as_code/06_OmnyMigrate.md](doc_as_code/06_OmnyMigrate.md) и
`OmnyMigrate/docs/migration-cutover.md`.

---

## 5. Ограничения

- импорт из **MySQL**-БД Zabbix пока не реализован (только PostgreSQL);
- перенос трендов (`trends*`) не реализован — только сырая история;
- TLS/PSK настройки агентов — см. [issue/issue_04_tls_psk.md](issue/issue_04_tls_psk.md).
