# OmnyDeploy

Оркестрация развёртывания всех сервисов Omny в Docker (production-стек).

## Состав

- `docker-compose.yml` — полный стек (сборка образов): PostgreSQL+TimescaleDB, NATS JetStream, omny-server, omny-frontend, omny-webservice, omny-gateway, omny-proxy, omny-agent.
- `docker-compose.prod.yml` — production-стек (готовые образы, без сборки).
- `config/` — конфигурации всех сервисов (монтируются в контейнеры).
- `init/` — инициализация БД (расширение `timescaledb`).
- `helm/` — Helm-чарт (минимальный рабочий: postgres, nats, server, frontend).
- `observability/` — Prometheus, OpenTelemetry-коллектор.
- `backup/` — резервное копирование (заготовка).
- `scripts/` — runbook-скрипты настройки мониторинга (см. ниже).
- `Makefile` — команды `up`/`down`/`logs`/`ps`/`clean`.

## Скрипты настройки мониторинга (`scripts/`)

Идемпотентные runbook-скрипты, накатывающие мониторинг на список ВМ через REST API.
Запускать на vm-1 (или с машины, откуда доступен `omny-server`).

| Скрипт | Назначение |
|--------|-----------|
| `provision_vms.sh` | Создаёт хосты + активные элементы CPU/Mem (`system.cpu.util`, `vm.memory.size[pused/used]`, `system.cpu.count`, `agent.ping`) |
| `setup_lld.sh` | Настраивает low-level discovery файловых систем: discovery-элемент `vfs.fs.discovery` + LLD-правило + прототип `vfs.fs.size[{#FSNAME},pfree]` |

### Использование

Укажите имена хостов из `Hostname` агентов через пробел. Скрипты принимают имена из латинских букв, цифр, точек, дефисов и подчёркиваний. Пароль задайте через переменную окружения или введите в Bash без отображения на экране. Для подключения по сети используйте HTTPS.

```bash
(
  set -e
  export BASE=http://localhost:8080 USERNAME=admin
  read -rsp 'Пароль Omny: ' PASSWORD
  echo
  export PASSWORD
  bash scripts/provision_vms.sh agent-01 agent-02
  bash scripts/setup_lld.sh agent-01 agent-02
)
```

Скрипты идемпотентны: повторный запуск не создаёт дублей (хосты ищутся по имени,
элементы — по `hostid+key`, LLD-правила — по `hostid+name`).

## Исходники для сборки

Go ищет общие модули по путям из `replace` в `go.mod` собираемого сервиса. Для OmnyServer, OmnyGateway и OmnyProxy нужны соседние каталоги `OmnyPkg/` и `OmnyProto/`. Для OmnyAgent, OmnyMigrate и OmnyWebservice нужен `OmnyPkg/`. В Go-коде используются имена модулей `omny.dev/pkg` и `omny.dev/proto`. Внешнему HTTP-клиенту исходники сервера не требуются.

Для сборки из чистого каталога выполните:

```sh
git clone https://github.com/OmnyVision/Omny.git
cd Omny
(cd OmnyServer && go build ./...)
```

Одна ревизия репозитория содержит сервисы и обе библиотеки. Compose использует тот же общий каталог как контекст сборки Go-образов.

## Быстрый старт

```bash
cd OmnyDeploy
cp .env.example .env
# отредактируйте .env: задайте POSTGRES_PASSWORD и JWT_SECRET
docker compose up -d --build
```

## Обязательные секреты

Секреты передаются через переменные окружения (файл `.env`, не попадает в git):

| Переменная | Назначение | Как сгенерировать |
|-----------|-----------|-------------------|
| `POSTGRES_PASSWORD` | Пароль БД | произвольный |
| `JWT_SECRET` | Секрет для JWT | `openssl rand -hex 32` |

Запуск без этих переменных завершится ошибкой (`POSTGRES_PASSWORD is required`,
`JWT_SECRET is required`). Реальные секреты **не хранятся** в tracked-файлах.

## Сервисы и порты

| Сервис | Порт (host) | Назначение |
|--------|-------------|-----------|
| omny-frontend | 808 | Веб-интерфейс (nginx) |
| omny-server | 8080 | REST API |
| omny-server | 9090 | gRPC (proxy/gateway) |
| omny-server | 10051 | trapper (активные агенты) |
| omny-webservice | 8081 | Отчёты/интеграции |
| omny-gateway | 9091 | gRPC GatewayService |
| omny-gateway | 10162/udp | SNMP traps |
| omny-proxy | 10052 | trapper прокси |
| omny-agent | 10050 | пассивный режим агента |
| postgres | 5432 | БД |
| nats | 4222/8222 | Шина событий |

## Первый запуск

1. Откройте `http://localhost:808`.
2. Создайте первого пользователя (bootstrap):
   ```bash
   curl -X POST http://localhost:8080/api/v1/users \
     -H 'Content-Type: application/json' \
     -d '{"username":"admin","password":"<password>","role":"admin"}'
   ```
3. Войдите в UI (admin / пароль).

## Helm-чарт

`helm/omny/` — минимальный рабочий chart: Secret, ConfigMap, Deployment и Service для
postgres, nats, omny-server и omny-frontend. Секреты задаются через `--set` или
Kubernetes Secrets, не в `values.yaml`.

```bash
helm install omny ./helm/omny \
  --set postgres.password=<secret> \
  --set server.jwtSecret=<secret>
```

Параметры тома JetStream, перенос действующего релиза и команды проверки описаны в [инструкции по хранилищу NATS](helm/omny/jetstream.md).
Для HA/TLS/mTLS и остальных сервисов (proxy/gateway/webservice) chart нужно расширять.

## Production-замечания

- Для TLS/mTLS и HA — см. `OmnyDocs/issue/issue_05_production_hardening.md`.
- Агент в контейнере — self-monitoring (мониторит сам стек Omny). Для мониторинга
  внешних хостов устанавливайте `omny-agent` на них отдельно.

## Остановка

```bash
docker compose down          # остановить (сохранить данные)
docker compose down -v       # остановить и удалить данные
```

## Проверки развёртывания

Запускайте проверки из каталога `OmnyDeploy`. Команда `make verify-unit` запускает [модульные тесты](verify/tests) без Docker. [Сценарии стенда и Zabbix](verify/scenarios) и [сценарии OmnyLogs](verify/scenarios/logs) используют [общие инструменты](verify/harness).

Для OmnyLogs имя цели соответствует имени модуля. Например, `make verify-logs-ingest` запускает `verify.scenarios.logs.ingest`. Для проверки доставки через исторический адаптер с совместимым прокси используйте `python3 -m verify.scenarios.logs.adapter --legacy-proxy`.

## Проверка чистой сборки и восстановления (DEP-02)

На Linux клонируйте репозиторий целиком. Для прогона нужны Git, Go 1.26, Node.js 22, Python 3.11 или новее и Docker с Compose v2. Команды из каталога `OmnyDeploy`:

```sh
make verify-smoke
make verify-recovery
```

В монорепозитории обе команды используют исходники текущего checkout. При проверке раздельных репозиториев они получают соседние репозитории по карте [ревизий](verify/revisions.tsv), проверяют SHA и чистоту исходников. По умолчанию используется HTTPS GitVerse. Для локального зеркала с bare-репозиториями задайте `OMNY_REPOSITORIES`. При выпуске сначала опубликуйте зафиксированные ревизии компонентов, затем обновите репозиторий поставки.

Smoke собирает модули, фронтенд и образы, проверяет обе конфигурации Compose и читает контрольную метрику и строку лога через защищённый API. Recovery дополнительно снимает физическую копию PostgreSQL, восстанавливает на новом томе и испытывает отдельный проект с двумя воркерами. Выделите runner с собственным Docker daemon для сборки тегов выпуска. Стенды используют случайные имена проектов, тестовые секреты и динамические порты на loopback.

В `verify-results/report.json` сохраняются версия стека, результаты, время восстановления и RPO по контрольной точке. Для каждого шарда отчёт содержит времена фактических опросов и пропуски или дополнительные опросы по пятисекундным интервалам относительно последней точки до остановки. Логи и состояния healthcheck сохраняются перед удалением временных проектов и их томов.

Поставка OmnyLogs с выделенной БД включается дополнительным файлом docker-compose.prod-logs.yml или параметром Helm logs.enabled. Чистая сборка использует make build-logs-release. Репетиция переноса и восстановления запускается через make verify-logs-transfer. [Этап 4 и эксплуатационные команды](backup/logs-cutover.md)
