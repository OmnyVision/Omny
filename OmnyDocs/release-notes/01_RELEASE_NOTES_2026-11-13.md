# Omny — Release Notes v0.1.0

**Дата выпуска:** 2026-11-13
**Ветка:** `main`
**Номер релиза:** 01

Полное описание реализованного функционала по состоянию на текущий момент.

## Обзор

Omny — система мониторинга ИТ-инфраструктуры на Go с микросервисной архитектурой,
API-first-дизайном и веб-интерфейсом на React. Совместима с агентами Zabbix
(`zabbix_agent`/`zabbix_agent2`) без переустановки.

## Сервисы

| Сервис | Модуль | Назначение |
|--------|--------|-----------|
| OmnyServer | `omny.dev/server` | Ядро: сбор, хранение, триггеры, API, RBAC |
| OmnyAgent | `omny.dev/agent` | Нативный агент (совместим с zabbix_agent2) |
| OmnyProxy | `omny.dev/proxy` | Распределённый сбор, буферизация |
| OmnyGateway | `omny.dev/gateway` | JMX + SNMP traps |
| OmnyWebservice | `omny.dev/webservice` | PDF-отчёты, webhook-интеграции |
| OmnyMigrate | `omny.dev/migrate` | Миграция с Zabbix |
| OmnyFrontend | — | Веб-интерфейс (React + Vite + Tailwind) |
| OmnyPkg | `omny.dev/pkg` | Общие пакеты (протокол, конфигурация, ошибки) |
| OmnyProto | `omny.dev/proto` | gRPC-контракты |
| OmnyDeploy | — | docker-compose + Helm |

## Реализованный функционал

### OmnyServer (ядро)

- **Сбор данных**: poller (пассивный опрос агентов, JSON + plain-fallback), trapper
  (порт 10051: `active checks`, `agent data`, `sender data`), simple checks (TCP-порт),
  internal-элементы (`omny[...]`).
- **Хранение**: PostgreSQL + TimescaleDB (гипертаблицы `history*`/`trends*`), пакетная
  запись, почасовая агрегация трендов, retention-политики.
- **Предобработка**: multiplier, trim, regex (Zabbix-синтаксис `\1`).
- **Триггеры**: парсер/вычислитель выражений, функции (last/min/max/avg/sum/count/
  nodata/change/diff), trigger engine, жизненный цикл проблем OK→PROBLEM→OK.
- **События/проблемы**: генерация, подтверждение (ack), recovery.
- **Шаблоны**: CRUD + привязка к хостам.
- **Обнаружение**: сетевое (диапазоны IP, TCP-проверки), авторегистрация активных
  агентов (`host_metadata`).
- **Дашборды/виджеты**, **IT-сервисы** (SLA-основа).
- **REST API** `/api/v1`: hosts, items, history, trends, triggers, problems, events,
  templates, autoreg, discoveryrules, discoveredhosts, dashboards, services, users, auditlog.
- **Аутентификация и RBAC**: JWT (login), роли admin/user/guest, bootstrap первого пользователя.
- **Аудит**: запись изменений в `auditlog`.
- **NATS JetStream**: шина событий (проблемы/события), at-least-once.
- **gRPC ProxyService**: `GetConfig` (конфигурация), `SendData` (запись истории).
- **WebSocket**: realtime-вещание проблем/событий.
- **Housekeeper**: очистка событий/аудита/закрытых проблем.
- **Observability**: `/metrics` (Prometheus), internal-элементы.
- **Миграции БД**: встроенные (goose-совместимые), 7 версий.

### OmnyAgent

- Пассивный (10050) и активный (10051) режимы, JSON + plain-fallback, `ZBX_NOTSUPPORTED`.
- Плагинная архитектура (in-process registry).
- Встроенные плагины: `agent.*`, `system.*`, `vm.memory.size`, `vfs.fs.size`, `proc.num`.
- Платформенные метрики: darwin + linux.
- `AllowKey`/`DenyKey`, конфигурация YAML (Zabbix-стиль).

### OmnyProxy

- Trapper (приём активных данных), spool (файловый буфер, at-least-once).
- Sender (gRPC `SendData` streaming + `GetConfig`), poller (пассивный опрос).
- Flush-цикл с ack-подтверждением и retry.

### OmnyGateway

- gRPC `GatewayService.CollectJMX` (JMX через Jolokia).
- SNMP trap receiver (UDP, gosnmp).

### OmnyWebservice

- PDF-отчёты (`/reports/hosts`).
- Webhook-интеграции: Slack, Telegram, PagerDuty (Events API v2).

### OmnyMigrate

- `templates` — импорт XML-шаблонов Zabbix 5.x–7.x (парсер + маппинг типов).
- `config` — импорт хостов/элементов/триггеров из БД Zabbix (PostgreSQL).
- `history` — перенос истории с маппингом `itemid`.
- `validate` — сверка Omny vs Zabbix.

### OmnyFrontend

- Экраны: **Objects** (список объектов), **Object detail** (информация + графики
  метрик с переключателем видимости), **Problems** (подтверждение), **Login**.
- Тёмная тема: акцент `#24bd6b`, текст `#edf0ee`; SVG-графики.

### OmnyPkg / OmnyProto

- Протокол агентов Zabbix (JSON/plain, active checks, agent data, sender data, TLS/PSK).
- Модель ошибок API, общие структуры конфигурации.
- gRPC-контракты `ProxyService`, `GatewayService`.

### OmnyDeploy

- docker-compose (PostgreSQL+TimescaleDB, NATS JetStream), Helm-чарт (заготовка).
- Observability (Prometheus/OTel), backup (заготовка).

## Инфраструктура и DevOps

- Dockerfiles для всех сервисов (multi-stage, distroless).
- OpenAPI-спецификация `/api/v1`.
- GitHub Actions CI (build/vet/test).
- nginx-конфигурация для фронтенда.

## Отложено (issue backlog)

См. `OmnyDocs/issue/`:
- `issue_01_alerting.md` — действия/уведомления/медиа-типы.
- `issue_02_backlog.md` — типы элементов, предобработка, веб-сценарии, логи.
- `issue_03_lld_xml_import.md` — LLD, импорт XML, наследование шаблонов.
- `issue_04_tls_psk.md` — TLS/PSK.
- `issue_05_production_hardening.md` — mTLS, трейсинг, HA/backup, масштабирование.
