# Настройка Omny — обзор и порядок развёртывания

Для установки с отдельной БД журналов дополните базовый Compose конфигурацией OmnyLogs. [Настройка и перенос журналов](11_OmnyLogs.md)


Два сценария запуска:

1. **Локально (демо/пробный)** — всё на одной машине через `OmnyDeploy` и
   `docker compose` (сборка образов из исходников).
2. **На ВМ (production)** — готовые образы переносятся на сервер и запускаются
   через `docker-compose.prod.yml` (без сборки).

Ключевой принцип: сначала поднимается инфраструктура (PostgreSQL+TimescaleDB и
NATS), затем ядро `omny-server`, затем всё остальное. Compose сам соблюдает
порядок через `depends_on` + healthcheck.

---

## Порядок развёртывания (по шагам)

### Шаг 0. Секреты (обязательно, один раз)

Создайте файл `.env` в `OmnyDeploy/` из шаблона:

```bash
cd Omny/OmnyDeploy
cp .env.example .env
```

Отредактируйте `.env` — обязательны **два** секрета:

| Переменная | Где указать | Как сгенерировать |
|-----------|-------------|-------------------|
| `POSTGRES_PASSWORD` | `.env` | произвольный стойкий пароль |
| `JWT_SECRET` | `.env` | `openssl rand -hex 32` |

Остальные переменные имеют безопасные значения по умолчанию (см. таблицу ниже).
Файл `.env` не попадает в git (он в `.gitignore`); `.env.example` — шаблон с
placeholder'ами, он в git.

### Шаг 1. Инфраструктура + ядро (одной командой)

```bash
cd Omny/OmnyDeploy
docker compose up -d --build      # локально, сборка образов
# или на ВМ (готовые образы):
docker compose -f docker-compose.prod.yml up -d
```

Что поднимется и в каком порядке (Compose сам выдерживает порядок):

1. `postgres` (TimescaleDB) — healthcheck `pg_isready`;
2. `nats` (JetStream) — healthcheck `/healthz`;
3. `omny-server` — ждёт `postgres`+`nats` healthy, применяет миграции;
4. `omny-frontend` — ждёт `omny-server` healthy;
5. `omny-gateway`, `omny-proxy`, `omny-webservice`, `omny-agent` — ждут `omny-server`.

Проверка:

```bash
docker compose ps                # все сервисы должны быть (healthy)
curl http://localhost:8080/readyz   # {"status":"ready"}
```

### Шаг 2. Первый пользователь (bootstrap)

Первый пользователь создаётся **без** аутентификации:

```bash
curl -X POST http://localhost:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<strong-password>","role":"admin"}'
```

Дальше логин `admin / <strong-password>` на `http://localhost:808`.

### Шаг 3. Агенты на мониторимых хостах

Для внешнего хоста Linux amd64 соберите агент отдельно. Команде сборки нужен компилятор x86_64-linux-musl-gcc.

```bash
cd Omny/OmnyAgent
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-linux-musl-gcc \
  go build -tags "netgo osusergo sqlite_omit_load_extension" -ldflags="-linkmode external -extldflags -static" -o omny-agent ./cmd/omny-agent
scp omny-agent user@host:/tmp/
ssh user@host 'sudo mv /tmp/omny-agent /usr/local/bin/ && sudo systemctl enable omny-agent'
```

Конфиг агента: `Server` (пассивный режим) или `ServerActive` (активный режим).
Подробности — [03_OmnyAgent](03_OmnyAgent.md) и [09_OmnyDeploy_VM](09_OmnyDeploy_VM.md).

### Шаг 4. Опционально

- `omny-proxy` — распределённый сбор для удалённых сетей.
- `omny-gateway` — SNMP/JMX-коллекторы.
- `omny-webservice` — отчёты/интеграции.
- `omny-migrate` — миграция с Zabbix (CLI).

---

## Все переменные окружения

Все переменные задаются **в файле `.env`** в `OmnyDeploy/` (для Compose) или в
окружении процесса (для standalone). Compose подставляет их в контейнеры через
`environment:` и в конфиги через `${VAR}`.

| Переменная | По умолчанию | Обязательна | Описание |
|-----------|--------------|-------------|----------|
| `POSTGRES_USER` | `omny` | нет | Пользователь PostgreSQL |
| `POSTGRES_PASSWORD` | — | **да** | Пароль PostgreSQL |
| `POSTGRES_DB` | `omny` | нет | Имя базы данных |
| `POSTGRES_PORT` | `5432` | нет | Host-порт PostgreSQL |
| `NATS_CLIENT_PORT` | `4222` | нет | Host-порт NATS client |
| `NATS_MONITOR_PORT` | `8222` | нет | Host-порт NATS monitoring |
| `JWT_SECRET` | — | **да** | Секрет подписи JWT |
| `FRONTEND_PORT` | `808` | нет | Host-порт веб-интерфейса |

Внутри сети Compose сервисы обращаются друг к другу по именам `postgres`, `nats`,
`omny-server`, `omny-gateway` и т.д. (см. `OmnyDeploy/config/*.yaml`).

---

## Порты (host)

| Сервис | Порт | Назначение |
|--------|------|-----------|
| omny-frontend | 808 | Веб-интерфейс (nginx) |
| omny-server | 8080 | REST API + `/readyz` + `/metrics` |
| omny-server | 9090 | gRPC (proxy/gateway) |
| omny-server | 10051 | trapper (активные агенты) |
| omny-webservice | 8081 | Отчёты/интеграции |
| omny-gateway | 9091 | gRPC GatewayService |
| omny-gateway | 10162/udp | SNMP traps |
| omny-proxy | 10052 | trapper прокси |
| omny-agent | 10050 | пассивный режим агента |
| postgres | 5432 | БД |
| nats | 4222/8222 | Шина событий |

---

## Документы по сервисам

- [01_OmnyDeploy](01_OmnyDeploy.md) — инфраструктура.
- [02_OmnyServer](02_OmnyServer.md) — ядро.
- [03_OmnyAgent](03_OmnyAgent.md) — агент.
- [04_OmnyProxy](04_OmnyProxy.md) — прокси.
- [05_OmnyGateway](05_OmnyGateway.md) — шлюзы.
- [06_OmnyWebservice](06_OmnyWebservice.md) — отчёты/интеграции.
- [07_OmnyMigrate](07_OmnyMigrate.md) — миграция.
- [08_OmnyFrontend](08_OmnyFrontend.md) — веб-интерфейс.
- [09_OmnyDeploy_VM](09_OmnyDeploy_VM.md) — развёртывание на ВМ.
- [10_Alerting_Templates](10_Alerting_Templates.md) — алертинг и шаблоны (how-to).
