# OmnyDeploy

Оркестрация развёртывания всех сервисов Omny в Docker.

## Состав

- `docker-compose.yml` — полный стек (сборка образов): PostgreSQL+TimescaleDB, NATS JetStream, omny-server, omny-frontend, omny-webservice, omny-gateway, omny-proxy, omny-agent.
- `docker-compose.prod.yml` — production-стек (готовые образы, без сборки).
- `config/` — конфигурации всех сервисов (монтируются в контейнеры).
- `init/` — инициализация БД (расширение `timescaledb`).
- `helm/` — Helm-чарт (минимальный рабочий: postgres, nats, server, frontend).
- `observability/` — Prometheus, OpenTelemetry-коллектор.
- `backup/` — парное физическое копирование PostgreSQL и проверяемое восстановление на новые тома.
- `docker-compose.restore.yml` — последний файл поверх prod + prod-logs или build + logs со всеми нужными дополнениями. Снимает публикации портов у назначения.
- `scripts/` — runbook-скрипты настройки мониторинга (см. ниже).
- `Makefile` — команды `up`/`down`/`logs`/`ps`/`clean`.

## Скрипты настройки мониторинга (`scripts/`)

Скрипты настраивают мониторинг ВМ через REST API. Запускайте их из каталога `OmnyDeploy` на машине с доступом к OmnyServer.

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

Для локального запуска нужны Docker и Compose v2. В корне репозитория создайте файл окружения для новой установки.

```sh
cd OmnyDeploy
cp -n .env.example .env
```

Заполните `.env`. Имена пользователя и БД должны совпадать с параметрами PostgreSQL. Для стенда с сетевым доступом сгенерируйте собственные секреты до первого запуска.

```dotenv
POSTGRES_USER=omny
POSTGRES_DB=omny
POSTGRES_PASSWORD=Lake71Pine42
JWT_SECRET=68b7ad19c4f207ed57903baea8d19b54c124e3d593e192ac0857b8bfa1d290cf
FRONTEND_PORT=808
```

В каталоге `OmnyDeploy` выполните

```sh
docker compose up -d --build --wait
docker compose ps
curl -i http://127.0.0.1:8080/readyz
```

Готовый сервер возвращает HTTP 200 и `{"status":"ready"}`. Если вернулся HTTP 503, проверьте поле `checks` и вывод `docker compose logs omny-server postgres nats`. В базовой конфигурации агент получает доступ на чтение к `/var/log` хоста. Сбор журналов в настройках агента по умолчанию выключен.

## Запуск на стенде

Для установки из готовых образов подготовьте тот же файл `.env` и конфигурации в `config/`. Убедитесь, что все образы из списка доступны на машине стенда. В каталоге `OmnyDeploy` выполните

```sh
docker compose -f docker-compose.prod.yml config --images
docker compose -f docker-compose.prod.yml up -d --wait
docker compose -f docker-compose.prod.yml ps
```

Откройте веб-интерфейс по адресу `http://monitor.example.org:808`, указав имя своего сервера. Для журналов подключите [отдельное хранилище OmnyLogs](../OmnyLogs/README.md#запуск-на-стенде).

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
| omny-proxy | 10053 | готовность и состояние очереди |
| omny-gateway | 9092 | готовность и метрики |
| omny-logs | 8083 | чтение журналов при подключённом локальном хранилище |
| postgres | 5432 | БД |
| nats | 4222/8222 | Шина событий |

## Доступ к агенту

В сборке и готовых образах агент подключён только к проектной сети `monitoring` под именем `omny-self`. Server, Proxy и подключённый OmnyLogs сохраняют свои остальные сети. Агенту не требуется доступ к PostgreSQL. Пассивный TCP на 10050 разрешён только именам `omny-server` и `omny-proxy`. HTTP на 10055 доступен всем участникам `monitoring` без авторизации. Не подключайте к ней посторонние контейнеры.

Из каталога `OmnyDeploy` в том же проекте и с тем же набором файлов Compose выполните

```bash
docker compose exec -T omny-agent wget -qO- http://localhost:10055/readyz
docker compose exec -T omny-agent wget -qO- http://localhost:10055/status
docker compose exec -T omny-server wget -qO- http://omny-self:10055/status
```

Ответ готовности содержит `"status":"ready"`. [Диагностика](../OmnyDocs/api/services.md#диагностика-omnyagent) показывает доставку обоих потоков. Для сетевой проверки на отдельном тестовом Docker используйте `python3 -m verify.scenarios.agent_network`.

При обновлении перенесите опрос с `localhost:10050` и `localhost:10055` хоста на доверенный клиент или `docker compose exec`. Внешнему оператору дайте защищённый доступ через SSH к узлу или авторизованный шлюз в доверенной сети. Для дополнительного пассивного клиента отдельно настройте сетевой маршрут и `Server`. Список `Server` не защищает HTTP.

Примените согласованный набор конфигурации и образов командой `docker compose up -d` с прежним именем проекта и теми же слоями. Для отката верните прежние файлы и образы с теми же `ServerActive`, `Hostname` и томом `agent-data`. До запуска старой конфигурации закройте её публикации правилами доступа или отдельным Compose-слоем. Повторите запуск и проверьте очередь. Не удаляйте тома.

## Первый запуск

В новой установке создайте администратора до открытия доступа к API по сети. Для последующих запросов создания пользователей требуется токен администратора.

```sh
curl -fsS http://127.0.0.1:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"Birch!63River","role":"admin"}'
```

Откройте `http://localhost:808` и войдите с указанными данными. Для работы через API сохраните поле `result.token` из ответа на запрос входа. Пример использует `jq`.

```sh
OMNY_TOKEN=$(curl -fsS http://127.0.0.1:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"Birch!63River"}' | jq -er '.result.token')
export OMNY_TOKEN
curl -fsS -H "Authorization: Bearer $OMNY_TOKEN" http://127.0.0.1:8080/api/v1/hosts
```

Ответ содержит список хостов в поле `result`. На новой установке он может быть пустым. Для создания хостов используйте [скрипты настройки мониторинга](#использование).

## Helm-чарт

`helm/omny/` — минимальный рабочий chart: Secret, ConfigMap, Deployment и Service для
postgres, nats, omny-server и omny-frontend. Секреты задаются через `--set` или
Kubernetes Secrets, не в `values.yaml`.

```bash
export POSTGRES_PASSWORD="$(openssl rand -hex 24)"
export JWT_SECRET="$(openssl rand -hex 32)"
helm install omny ./helm/omny \
  --set postgres.password="$POSTGRES_PASSWORD" \
  --set server.jwtSecret="$JWT_SECRET"
```

[Том PostgreSQL](helm/omny/postgres.md) — переход со старого чарта, резервирование, проверка и повторное подключение.

Параметры тома JetStream, перенос действующего релиза и команды проверки описаны в [инструкции по хранилищу NATS](helm/omny/jetstream.md).
Для HA/TLS/mTLS и остальных сервисов (proxy/gateway/webservice) chart нужно расширять.

## Мониторинг внешних хостов

- Агент в контейнере — self-monitoring (мониторит сам стек Omny). Для мониторинга
  внешних хостов устанавливайте `omny-agent` на них отдельно.

## Остановка

Для базовой локальной установки выполните `docker compose down`, для стенда из готовых образов — `docker compose -f docker-compose.prod.yml down`. Если подключали OmnyLogs, перечислите те же файлы `-f` в том же порядке, что при запуске. Именованные тома с данными сохранятся.

## Обновление действующего проекта

По `docker ps -a --format '{{.ID}} {{.Label "com.docker.compose.project"}} {{.Label "com.docker.compose.service"}}'` найдите исходное имя проекта и роли. Сохраните согласованные закрытые копии, конфиги, версии образов и очереди с адресатами. Установите фактический порядок файлов, окружение и профили. Для обновления укажите прежний `-p`, даже если поменялся каталог. До записи сравните вывод `docker compose -p site -f docker-compose.prod.yml config --volumes`, реальные имена из локального рендера и `docker inspect --format '{{json .Mounts}}' ID` для каждого сервиса. При использовании дополнительных файлов повторите все `-f`. Не публикуйте полный config. При расхождении имён томов или точек монтирования остановитесь.

Имена контейнеров теперь назначает Compose. Для автоматизации используйте ключи сервисов, например для базового production-проекта с именем site

```bash
docker compose -p site -f docker-compose.prod.yml ps -q postgres
docker compose -p site -f docker-compose.prod.yml logs postgres
docker compose -p site -f docker-compose.prod.yml exec postgres pg_isready -U omny
```

Обновите внешние скрипты и согласуйте окно пересоздания контейнеров. Сохранение `postgres_data`, `logs_pgdata`, `nats_data`, `agent-data`, `poll_journal`, `proxy_spool`, `gateway_queue` и `logs_witness` не исключает простой. Для отката до записи новых данных проверьте доступность прежних глобальных имён, затем верните совместимые образы, файлы, исходное имя проекта и тома. После новых записей требуется отдельная сверка. Не очищайте тома при откате.

[Репетиция восстановления](backup/logs-cutover.md#репетиция-физического-восстановления) выполняется под другим именем без обновления действующего стека. При отказе оставьте источник на месте и изолируйте незавершённое назначение.

## Проверки развёртывания

Запускайте проверки из каталога `OmnyDeploy`. Команда `make verify-unit` запускает [модульные тесты](verify/tests) без Docker. [Сценарии стенда и Zabbix](verify/scenarios) и [сценарии OmnyLogs](verify/scenarios/logs) используют [общие инструменты](verify/harness).

Для OmnyLogs имя цели соответствует имени модуля. Например, `make verify-logs-ingest` запускает `verify.scenarios.logs.ingest`. Для проверки доставки через исторический адаптер с совместимым прокси используйте `python3 -m verify.scenarios.logs.adapter --legacy-proxy`.

## Проверка чистой сборки и восстановления

На Linux клонируйте репозиторий целиком. Для прогона нужны Git, Go 1.26, Node.js 22, Python 3.11 или новее и Docker с Compose v2. Команды из каталога `OmnyDeploy`:

```sh
make verify-unit
make verify-restore-isolation
make verify-smoke
make verify-recovery
```

Для `verify-restore-isolation` требуется Docker Compose v2 с поддержкой `!reset` и `!override` (проверено на 2.34.0). Сценарий рендерит комплекты поставки без удаления полей, создаёт одноразовый источник с двумя базами и тестовыми таблицами, проверяет отказы и физическое восстановление рядом с ним, затем повторно подключает тома назначения. Стенд проверяет отсутствие строки, конкурирующую блокировку и разрыв каждого из трёх соединений PostgreSQL во время второго архива. После отказа он проверяет освобождение строк и запрет восстановления неполной пары, затем создаёт новую копию. Приложения на копии не запускаются. Реальные схемы и владение данными отдельно проверяет `make verify-logs-ownership`.

В монорепозитории smoke и recovery используют исходники текущего checkout. При проверке раздельных репозиториев они получают соседние репозитории по карте [ревизий](verify/revisions.tsv), проверяют SHA и чистоту исходников. По умолчанию используется HTTPS GitVerse. Для локального зеркала с bare-репозиториями задайте `OMNY_REPOSITORIES`. При выпуске сначала опубликуйте зафиксированные ревизии компонентов, затем обновите репозиторий поставки.

Smoke собирает модули, фронтенд и образы, проверяет обе конфигурации Compose и отправляет контрольную метрику со значением 1729 и проверяет через защищённый API хост, элемент, время и значение. Recovery дополнительно снимает физическую копию PostgreSQL, восстанавливает на новом томе и испытывает отдельный проект с двумя воркерами. Выделите runner с собственным Docker daemon для сборки тегов выпуска. Стенды используют случайные имена проектов, тестовые секреты и динамические порты на loopback.

В `verify-results/report.json` сохраняются версия стека, результаты, время восстановления и RPO по контрольной точке. Для каждого шарда отчёт содержит времена фактических опросов и пропуски или дополнительные опросы по пятисекундным интервалам относительно последней точки до остановки. Логи и состояния healthcheck сохраняются перед удалением временных проектов и их томов.

Поставка OmnyLogs с выделенной БД включается дополнительным файлом docker-compose.prod-logs.yml или параметром Helm logs.enabled. Чистая сборка использует make build-logs-release. Репетиция переноса и восстановления запускается через make verify-logs-transfer. [Перенос и восстановление журналов](backup/logs-cutover.md)
