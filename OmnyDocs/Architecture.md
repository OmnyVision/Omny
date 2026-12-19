# Omny — Архитектура

Здесь описаны компоненты и потоки данных в Omny v0.2.1. Планируемые изменения вынесены в [целевую архитектуру](docs_target_architecture.md) и [дорожную карту](docs_roadmap.md).

---

## 1. Общая схема

```mermaid
flowchart TD
    FE[omny-frontend<br/>SPA: objects / problems / graphs]
    SVR[omny-server<br/>scheduler · poller · trapper<br/>preprocessor · triggers<br/>discovery · housekeeper · API]
    PRX[omny-proxy<br/>remote net]
    AG[zabbix_agent / omny-agent]
    DB[(PostgreSQL + TimescaleDB<br/>config tables · hypertables)]

    LOG[OmnyLogs]
    LDB[(PostgreSQL omny_logs)]
    FE -- "GET /api/v1/logs" --> LOG
    AG -- "log data по mTLS" --> LOG
    PRX -- "WriteProxy по mTLS" --> LOG
    LOG -- "LogsControl: хосты и идентификаторы" --> SVR
    LOG --> LDB
    FE -- "REST + WebSocket" --> SVR
    PRX -- "gRPC" --> SVR
    PRX -- "agent proto" --> AG
    SVR -- "passive 10050" --> AG
    AG -- "active 10051 (agent data)" --> SVR
    SVR -- "SQL (config + history)" --> DB
```

Поток данных:

```mermaid
flowchart TD
    A[Сбор: poller / trapper] --> B[Предобработка: multiplier, trim, regex]
    B --> C[Запись в history*: TimescaleDB]
    C --> D[Агрегация в trends*: по часам]
    C --> E[Триггеры: события / проблемы]
    E --> F[Публикация: WebSocket / NATS JetStream]
```

---

## 2. Микросервисы

| Сервис | Назначение |
|--------|-----------|
| **omny-server** | Ядро: сбор, хранение, триггеры, обнаружение, API, RBAC |
| **omny-agent** | Нативный агент (совместим с `zabbix_agent2`) |
| **omny-logs** | Приём, хранение, очистка и выдача журналов ВМ |
| **omny-proxy** | Распределённый сбор, буферизация |
| **omny-gateway** | JMX (Jolokia) + SNMP traps |
| **omny-webservice** | PDF-отчёты, webhook-интеграции |
| **omny-migrate** | CLI миграции с Zabbix |
| **omny-frontend** | Веб-интерфейс (React) |
| **OmnyPkg** | Общие Go-пакеты |
| **OmnyProto** | gRPC-контракты |
| **omny-deploy** | docker-compose + Helm |

---

## 3. Хранилище данных

- **PostgreSQL** — конфигурация (хосты, элементы, триггеры, шаблоны, пользователи).
- **TimescaleDB** — история и тренды (гипертаблицы, retention).
- **PostgreSQL журналов** — отдельная БД OmnyLogs для записей ВМ, квитанций и состояния синхронизации.

---

## 4. Внутренняя коммуникация

| Канал | Технология |
|-------|-----------|
| Внешний API | REST (JSON), `/api/v1` |
| Внутренний API | gRPC (server ↔ proxy ↔ gateway) |
| Шина событий | NATS JetStream (at-least-once) |
| Реальное время | WebSocket |
| БД | SQL (основная БД OmnyServer и отдельная БД журналов OmnyLogs) |

---

## 5. Масштабирование

- Для ролей `worker` и `all` нужен постоянный [журнал опроса](../OmnyServer/README.md). При добавлении реплик проверьте разделение заданий между воркерами и доступ к тому журнала.
- `omny-proxy` — на каждую удалённую сеть.
- TimescaleDB — вертикальное масштабирование + репликация.

---

## 6. Ключевые архитектурные решения

1. **Go везде** — единый язык, простая сборка, низкий оверхед.
2. **PostgreSQL + TimescaleDB** — одна БД для конфигурации и метрик.
3. **Совместимость с протоколом агентов Zabbix** — бесшовная миграция.
4. **API-first** — фронтенд и интеграции через единый REST/gRPC API.
5. **NATS JetStream** — асинхронная шина событий, at-least-once.
