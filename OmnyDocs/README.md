# Omny

**Omny** — система мониторинга ИТ-инфраструктуры, написанная на Go с микросервисной
архитектурой, API-first-дизайном и веб-интерфейсом на React. Совместима с агентами
Zabbix (`zabbix_agent` / `zabbix_agent2`) без переустановки — существующие агенты
просто перенаправляются на Omny.

---

## Что умеет Omny

- **Сбор метрик** — агенты (пассивный/активный режим), simple checks (TCP-порт), trapper (`zabbix_sender`).
- **Хранение** — PostgreSQL (конфигурация) + TimescaleDB (история/тренды, гипертаблицы).
- **Журналы ВМ** — OmnyLogs хранит записи в отдельной PostgreSQL. В карточке хоста доступны фильтр по источнику и постраничное чтение. [Настройка OmnyLogs](settings/11_OmnyLogs.md)
- **Триггеры и проблемы** — выражения, жизненный цикл OK → PROBLEM → OK, подтверждение.
- **Алертинг** — действия, медиа-типы (webhook/SMTP/script), уведомления с повторами,
  maintenance-подавление и suppression-правила.
- **Обнаружение** — сетевое сканирование (TCP), авторегистрация агентов (`host_metadata`).
- **Шаблоны** — переиспользуемые наборы, привязка к хостам.
- **Миграция с Zabbix** — импорт шаблонов (XML), конфигурации и истории.
- **Безопасность** — JWT + RBAC (admin/user/guest), аудит изменений.
- **Веб-интерфейс** — тёмный UI: объекты, графики, проблемы.

---

## Какие объекты можно мониторить

Текущая реализация мониторит **хосты** (серверы, ВМ, контейнеры) через агентов
(`omny-agent` или существующие `zabbix_agent`/`zabbix_agent2`).

Доступные метрики (через агент):

| Группа | Метрики |
|--------|---------|
| CPU | загрузка (%), количество ядер |
| Память | всего / доступно / занято / использование (%) |
| Диск | размер / свободно / занято / свободно (%) |
| Система | uptime, hostname, ОС, версия агента, ping |
| Процессы | количество процессов по имени (`proc.num`) |

Также сервер выполняет **simple checks** (проверка TCP-порта) и собирает **internal**
метрики самого Omny.

Типы элементов, которые ещё не реализованы (SNMP, HTTP, JMX, calculated/aggregate и др.)
— см. [docs_monitoring.md](docs_monitoring.md) и [issue/issue_02_backlog.md](issue/issue_02_backlog.md).

---

## Нагрузочные характеристики

Ориентировочные требования (без формального нагрузочного тестирования; зависят от
количества элементов, интервалов опроса и объёма истории).

| Сервис | Ресурсы | Примечание |
|--------|---------|-----------|
| `omny-server` | ~100–200 МБ RAM, 1 vCPU | масштабируется горизонтально (stateless) |
| `omny-agent` | < 20 МБ RAM, пренебрежимо CPU | один бинарник на хост |
| `omny-proxy` | ~50 МБ RAM | буфер на диске, at-least-once |
| `omny-gateway` | ~50 МБ RAM | JMX + SNMP traps |
| `omny-webservice` | ~50 МБ RAM | PDF-генерация |
| `PostgreSQL + TimescaleDB` | основной потребитель; зависит от объёма | пакетная запись, гипертаблицы |
| `omny-frontend` | статика (nginx) | минимальный расход |

**Рабочая конфигурация (проверено на практике):** 1 vCPU / 2 ГБ RAM на каждой ВМ,
сервер + полный стек в Docker на одной ВМ, агенты — на остальных.

Ограничения текущей реализации, влияющие на нагрузку: опрос выполняется периодическим
циклом (тик), запись истории — пакетная (по таймеру/порогу), тренды — почасовая
агрегация. Для высоконагруженных сценариев (десятки тысяч элементов) рекомендуется
отдельный БД-хост и несколько реплик `omny-server`.

---

## Архитектура (микросервисы)

| Сервис | Назначение |
|--------|-----------|
| **OmnyServer** | Ядро: сбор, хранение, триггеры, API, RBAC |
| **OmnyAgent** | Нативный агент (совместим с `zabbix_agent2`) |
| **OmnyProxy** | Распределённый сбор в удалённых сетях, буферизация |
| **OmnyGateway** | Шлюзы JMX и SNMP traps |
| **OmnyWebservice** | PDF-отчёты, webhook-интеграции |
| **OmnyMigrate** | CLI миграции с Zabbix |
| **OmnyFrontend** | Веб-интерфейс (React) |
| **OmnyPkg** | Общие Go-пакеты (протокол, конфигурация) |
| **OmnyProto** | gRPC-контракты |
| **OmnyDeploy** | docker-compose + Helm |

---

## Технологический стек

| Слой | Технология |
|------|-----------|
| Язык | **Go** (server, agent, proxy, gateway, webservice, migrate) |
| БД конфигурации | **PostgreSQL** (JSONB, транзакции) |
| БД метрик | **TimescaleDB** (гипертаблицы, сжатие, retention) |
| Шина событий | **NATS JetStream** (at-least-once) |
| Внутренний API | **gRPC** (server ↔ proxy ↔ gateway) |
| Внешний API | **REST/JSON** (`/api/v1`), JWT Bearer |
| Реальное время | **WebSocket** |
| Фронтенд | **React + TypeScript + Vite + Tailwind CSS** |
| Агент | **Go**, плагинная архитектура |
| Миграции БД | встроенные (goose-совместимые) |
| Деплой | **Docker + docker-compose + Helm** |
| Аутентификация | **JWT** + RBAC (admin/user/guest) |

---

## Репозитории

| Репозиторий | Описание |
|-------------|----------|
| [OmnyServer](https://gitverse.ru/omny/OmnyServer) | Ядро системы |
| [OmnyAgent](https://gitverse.ru/omny/OmnyAgent) | Нативный агент |
| [OmnyProxy](https://gitverse.ru/omny/OmnyProxy) | Распределённый сбор |
| [OmnyGateway](https://gitverse.ru/omny/OmnyGateway) | JMX + SNMP traps |
| [OmnyWebservice](https://gitverse.ru/omny/OmnyWebservice) | Отчёты, интеграции |
| [OmnyMigrate](https://gitverse.ru/omny/OmnyMigrate) | Миграция с Zabbix |
| [OmnyFrontend](https://gitverse.ru/omny/OmnyFrontend) | Веб-интерфейс |
| [OmnyPkg](https://gitverse.ru/omny/OmnyPkg) | Общие Go-пакеты |
| [OmnyProto](https://gitverse.ru/omny/OmnyProto) | gRPC-контракты |
| [OmnyDeploy](https://gitverse.ru/omny/OmnyDeploy) | Развёртывание |
| [OmnyDocs](https://gitverse.ru/omny/OmnyDocs) | Документация (этот репозиторий) |

---

## Документация

### Общая

- [Architecture](Architecture.md) — общая архитектура, микросервисы, потоки данных.
- [docs_server](docs_server.md) — ядро: планировщик, предобработка, триггеры, алертинг.
- [docs_agent](docs_agent.md) — нативный агент, плагины, конфигурация.
- [docs_agent_protocol](docs_agent_protocol.md) — протокол агентов Zabbix (ключ к совместимости).
- [docs_proxy](docs_proxy.md) — прокси, буферизация.
- [docs_monitoring](docs_monitoring.md) — объекты мониторинга, типы элементов.
- [docs_triggers_events](docs_triggers_events.md) — триггеры, проблемы, уведомления.
- [docs_discovery](docs_discovery.md) — сетевое обнаружение, авторегистрация, LLD.
- [docs_database](docs_database.md) — схема БД, TimescaleDB.
- [docs_api](docs_api.md) — REST/gRPC API, аутентификация, RBAC.
- [docs_migration](docs_migration.md) — миграция с Zabbix.
- [docs_frontend](docs_frontend.md) — веб-интерфейс.
- [docs_roadmap](docs_roadmap.md) — дорожная карта.

### Код по сервисам (doc-as-code)

- [Индекс](doc_as_code/00_index.md)
- [OmnyServer](doc_as_code/01_OmnyServer.md)
- [OmnyAgent](doc_as_code/02_OmnyAgent.md)
- [OmnyProxy](doc_as_code/03_OmnyProxy.md)
- [OmnyGateway](doc_as_code/04_OmnyGateway.md)
- [OmnyWebservice](doc_as_code/05_OmnyWebservice.md)
- [OmnyMigrate](doc_as_code/06_OmnyMigrate.md)
- [OmnyFrontend](doc_as_code/07_OmnyFrontend.md)
- [OmnyPkg](doc_as_code/08_OmnyPkg.md)
- [OmnyProto](doc_as_code/09_OmnyProto.md)
- [OmnyDeploy](doc_as_code/10_OmnyDeploy.md)

### Настройка и развёртывание

- [Обзор](settings/00_overview.md)
- [OmnyDeploy](settings/01_OmnyDeploy.md)
- [OmnyServer](settings/02_OmnyServer.md)
- [OmnyAgent](settings/03_OmnyAgent.md)
- [OmnyProxy](settings/04_OmnyProxy.md)
- [OmnyGateway](settings/05_OmnyGateway.md)
- [OmnyWebservice](settings/06_OmnyWebservice.md)
- [OmnyMigrate](settings/07_OmnyMigrate.md)
- [OmnyFrontend](settings/08_OmnyFrontend.md)
- [Развёртывание на ВМ](settings/09_OmnyDeploy_VM.md)
- [Алертинг и шаблоны](settings/10_Alerting_Templates.md)

### Релизы и задачи

- [Release Notes v0.1.0](release-notes/01_RELEASE_NOTES_2026-11-13.md)
- [Changelog](release-notes/02_CHANGELOG_2026-11-14.md)
- [Hardening (план аудита)](release-notes/03_HARDENING_2026-11-14.md)
- [Frontend UX improvements](release-notes/04_FRONTEND_2026-11-15.md)
- [Alerting, Templates, Health/Readiness](release-notes/05_RELEASE_NOTES_2026-11-16.md)
- [Item types и производительность БД](release-notes/06_RELEASE_NOTES_2026-11-16.md)
- [Alerting: эскалации, recovery, несколько операций](release-notes/07_RELEASE_NOTES_2026-11-16.md)
- [Доделка задач 01/03/04/05/06](release-notes/08_RELEASE_NOTES_2026-11-17.md)
- [Event correlation, time periods, suppression](release-notes/09_RELEASE_NOTES_2026-11-17.md)
- [Low-Level Discovery (LLD)](release-notes/10_RELEASE_NOTES_2026-11-18.md)
- [Issue: Алертинг](issue/issue_01_alerting.md)
- [Issue: Бэклог](issue/issue_02_backlog.md)
- [Issue: LLD и импорт XML](issue/issue_03_lld_xml_import.md)
- [Issue: TLS/PSK](issue/issue_04_tls_psk.md)
- [Issue: Production hardening](issue/issue_05_production_hardening.md)

---

## Быстрый старт

```bash
# Локально (docker compose)
cd OmnyDeploy
cp .env.example .env
docker compose up -d --build

# Фронтенд: http://localhost:808
# Первый пользователь создаётся отдельным bootstrap-запросом (см. OmnyDeploy/README.md).
```

Подробнее — [Развёртывание на ВМ](settings/09_OmnyDeploy_VM.md).
