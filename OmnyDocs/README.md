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

Поддерживаемые типы элементов описаны в [руководстве по мониторингу](docs_monitoring.md).

---

## Нагрузочные характеристики

Ориентировочные требования (без формального нагрузочного тестирования; зависят от
количества элементов, интервалов опроса и объёма истории).

| Сервис | Ресурсы | Примечание |
|--------|---------|-----------|
| `omny-server` | ~100–200 МБ RAM, 1 vCPU | для воркеров требуется постоянный журнал опроса |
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
отдельный БД-хост. При добавлении реплик учитывайте [требования к воркерам и журналу опроса](../OmnyServer/README.md).

---

## Архитектура (микросервисы)

| Сервис | Назначение |
|--------|-----------|
| **OmnyServer** | Ядро: сбор, хранение, триггеры, API, RBAC |
| **OmnyAgent** | Нативный агент (совместим с `zabbix_agent2`) |
| **OmnyLogs** | Приём, хранение и чтение журналов ВМ |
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

## Компоненты Omny

| Каталог | Описание |
|-------------|----------|
| [OmnyServer](../OmnyServer) | Ядро системы |
| [OmnyAgent](../OmnyAgent) | Нативный агент |
| [OmnyProxy](../OmnyProxy) | Распределённый сбор |
| [OmnyLogs](../OmnyLogs) | Хранение журналов |
| [OmnyGateway](../OmnyGateway) | JMX + SNMP traps |
| [OmnyWebservice](../OmnyWebservice) | Отчёты, интеграции |
| [OmnyMigrate](../OmnyMigrate) | Миграция с Zabbix |
| [OmnyFrontend](../OmnyFrontend) | Веб-интерфейс |
| [OmnyPkg](../OmnyPkg) | Общие Go-пакеты |
| [OmnyProto](../OmnyProto) | gRPC-контракты |
| [OmnyDeploy](../OmnyDeploy) | Развёртывание |
| [OmnyDocs](../OmnyDocs) | Документация |

---

## Документация

### Общая

- [Текущая архитектура](Architecture.md) — компоненты и потоки данных.
- [Дорожная карта](docs_roadmap.md) — этапы развития и сценарии проверки.
- [Публикация документации в Wiki](docs_publication.md) — добавление страниц и локальная проверка.
- [Целевая архитектура](docs_target_architecture.md) — распределённый сбор, хранение и анализ инцидентов.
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
- [OmnyLogs](settings/11_OmnyLogs.md)

---

## Быстрый старт

Выберите [локальный запуск](../README.md#локальный-запуск) или [установку на стенде](../OmnyDeploy/README.md#запуск-на-стенде). Перед запуском задайте собственные `POSTGRES_PASSWORD` и `JWT_SECRET`. Затем [создайте администратора](../OmnyDeploy/README.md#первый-запуск).

Для установки на нескольких машинах см. [развёртывание на ВМ](settings/09_OmnyDeploy_VM.md).
