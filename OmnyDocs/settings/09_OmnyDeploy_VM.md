# Развёртывание Omny на ВМ (production)

Для установки с отдельной БД журналов дополните базовый Compose конфигурацией OmnyLogs. [Настройка и перенос журналов](11_OmnyLogs.md)


Историческая инструкция по развёртыванию Omny на трёх виртуальных машинах. Перед повторением подтвердите актуальность inventory, IP-адресов, firewall rules, Docker версии и образов. Это не заменяет текущий эксплуатационный runbook.

## Топология

| ВМ | Публичный IP (пример) | Внутренний IP (пример) | Роль |
|----|--------------|---------------|------|
| vm-CyberNova-1 | 176.123.161.21 | 10.0.0.7 | Все сервисы в Docker |
| vm-CyberNova-2 | 87.242.101.93 | 10.0.0.8 | Агент (нативный) |
| vm-CyberNova-3 | 87.242.100.101 | 10.0.0.9 | Агент (нативный) |

Все ВМ — Ubuntu 22.04.5 LTS, x86_64, 1 CPU / 2 GB RAM, в одной внутренней сети
`10.0.0.0/24`.

**Ключевой момент:** публичные IP закрыты облачным firewall (открыт только SSH/22).
Связь между ВМ идёт по **внутренним IP** (`10.0.0.x`).

---

## 1. Подготовка (на машине сборки)

Сборка выполняется на машине разработчика (может быть arm64 — Mac), затем артефакты
переносятся на ВМ.

### 1.1 Сборка агента (нативный бинарник)

На машине сборки нужен кросс-компилятор x86_64-linux-musl-gcc для SQLite.

```bash
cd Omny/OmnyAgent
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-linux-musl-gcc \
  go build -tags "netgo osusergo sqlite_omit_load_extension" -ldflags="-linkmode external -extldflags -static" -o omny-agent-linux-amd64 ./cmd/omny-agent
```

Получаем статический бинарник `omny-agent-linux-amd64`.

### 1.2 Сборка Docker-образов (amd64)

ВМ — x86_64, поэтому образы собираются с `--platform linux/amd64` (даже на arm64 Mac):

```bash
cd Omny
docker buildx build --platform linux/amd64 --load -t omny-server:0.1.0    -f OmnyServer/Dockerfile .
docker buildx build --platform linux/amd64 --load -t omny-agent:0.1.0     -f OmnyAgent/Dockerfile .
docker buildx build --platform linux/amd64 --load -t omny-proxy:0.1.0     -f OmnyProxy/Dockerfile .
docker buildx build --platform linux/amd64 --load -t omny-gateway:0.1.0    -f OmnyGateway/Dockerfile .
docker buildx build --platform linux/amd64 --load -t omny-webservice:0.1.0 -f OmnyWebservice/Dockerfile .
cd OmnyFrontend
docker buildx build --platform linux/amd64 --load -t omny-frontend:0.1.0 .
```

> Dockerfile'ы Go-сервисов используют контекст родительского каталога `Omny/`
> (monorepo с `replace`-директивами на `OmnyPkg` и `OmnyProto`).

---

## 2. Развёртывание агентов (vm-2, vm-3)

### 2.1 Копирование бинарника

```bash
scp -i ~/.ssh/id_rsa omny-agent-linux-amd64 sergejdzafarov@87.242.101.93:/tmp/omny-agent
scp -i ~/.ssh/id_rsa omny-agent-linux-amd64 sergejdzafarov@87.242.100.101:/tmp/omny-agent
```

### 2.2 Установка и настройка (на каждой ВМ)

```bash
sudo mv /tmp/omny-agent /usr/local/bin/omny-agent
sudo chmod +x /usr/local/bin/omny-agent
sudo mkdir -p /etc/omny
```

Конфиг `/etc/omny/omny-agent.yaml` (для vm-2; для vm-3 — `Hostname: "vm-CyberNova-3"`):

```yaml
Server: "10.0.0.7"              # внутренний IP vm-1 (пассивный режим)
ServerActive: "10.0.0.7:10051"  # внутренний IP vm-1 (активный режим)
Hostname: "vm-CyberNova-2"
HostMetadata: "linux ubuntu"
ListenPort: 10050
Timeout: 3
```

> **Важно:** используется внутренний IP `10.0.0.7`, а не публичный — публичный
> закрыт firewall.

systemd-юнит `/etc/systemd/system/omny-agent.service`:

```ini
[Unit]
Description=Omny Agent
After=network.target

[Service]
Type=simple
ExecStart=/usr/local/bin/omny-agent -config /etc/omny/omny-agent.yaml
Restart=always
RestartSec=5

[Install]
WantedBy=multi-user.target
```

Запуск:

```bash
sudo systemctl daemon-reload
sudo systemctl enable omny-agent
sudo systemctl restart omny-agent
systemctl is-active omny-agent   # должно быть "active"
```

---

## 3. Развёртывание полного стека (vm-1)

### 3.1 Перенос образов

```bash
docker save omny-server:0.1.0 omny-agent:0.1.0 omny-proxy:0.1.0 \
  omny-gateway:0.1.0 omny-webservice:0.1.0 omny-frontend:0.1.0 \
  | ssh -i ~/.ssh/id_rsa sergejdzafarov@176.123.161.21 'sudo docker load'
```

> `postgres` (timescale) и `nats` НЕ переносятся — vm-1 скачает их из Docker Hub.

### 3.2 Перенос compose и конфигов

```bash
ssh sergejdzafarov@176.123.161.21 'mkdir -p ~/omny/config ~/omny/init'
scp docker-compose.prod.yml sergejdzafarov@176.123.161.21:~/omny/docker-compose.yml
scp config/*.yaml sergejdzafarov@176.123.161.21:~/omny/config/
scp init/*.sql sergejdzafarov@176.123.161.21:~/omny/init/
```

### 3.3 Запуск

```bash
ssh sergejdzafarov@176.123.161.21
cd ~/omny
sudo docker-compose up -d
sudo docker-compose ps
```

> На vm-1 установлен `docker-compose` (standalone v5.5.1), а НЕ плагин `docker compose`.
> Поэтому команда — `docker-compose` (через дефис). Docker требует `sudo`.

### 3.4 Порты

| Сервис | Порт (host) |
|--------|-------------|
| omny-frontend | **808** |
| omny-server (REST) | 8080 |
| omny-server (gRPC) | 9090 |
| omny-server (trapper) | 10051 |
| omny-webservice | 8081 |
| omny-gateway | 9091, 10162/udp |
| omny-proxy | 10052 |
| omny-agent | 10050 |

> Порт 80 на vm-1 занят существующим nginx, поэтому фронт вынесен на **808**.

---

## 4. Настройка мониторинга (bootstrap)

### 4.1 Создание admin-пользователя

```bash
curl -X POST http://localhost:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<strong-unique-password>","role":"admin"}'
```

### 4.2 Логин и получение токена

```bash
TOKEN=$(curl -s -X POST http://localhost:8080/api/v1/auth/login \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<strong-unique-password>"}' \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["result"]["token"])')
```

### 4.3 Создание хостов и активных элементов

Для каждой ВМ создаётся хост + активные элементы (type=7):

```bash
AUTH="Authorization: Bearer $TOKEN"

# хост
HOSTID=$(curl -s -X POST http://localhost:8080/api/v1/hosts -H "$AUTH" \
  -H 'Content-Type: application/json' \
  -d '{"name":"vm-CyberNova-2","visible_name":"vm-CyberNova-2","status":0}' \
  | python3 -c 'import sys,json; print(json.load(sys.stdin)["result"]["hostid"])')

# активные элементы (type=7)
# ВАЖНО: $item — это пары ключ:значение БЕЗ внешних фигурных скобок,
# чтобы итоговый JSON получился корректным.
for item in \
  '"name":"Agent ping","key":"agent.ping","value_type":3,"delay":"30"' \
  '"name":"Uptime","key":"system.uptime","value_type":3,"delay":"30"' \
  '"name":"Available memory","key":"vm.memory.size[available]","value_type":3,"delay":"30"' \
  '"name":"Free disk /","key":"vfs.fs.size[/,free]","value_type":3,"delay":"30"' \
  '"name":"CPU count","key":"system.cpu.count","value_type":3,"delay":"60"}' \
  '"name":"Hostname","key":"system.hostname","value_type":1,"delay":"60"}'; do
  curl -s -X POST http://localhost:8080/api/v1/items -H "$AUTH" \
    -H 'Content-Type: application/json' \
    -d "{\"hostid\":$HOSTID,\"type\":7,$item}" > /dev/null
done
```

Повторить для `vm-CyberNova-3`.

> Агенты в активном режиме запрашивают список проверок каждые 120 секунд
> (`RefreshActiveChecks`), поэтому данные начинают поступать в течение ~2 минут
> после создания элементов.

---

## 5. Проверка

```bash
# здоровье сервера
curl http://localhost:8080/healthz          # {"status":"ok"}

# фронтенд
curl -o /dev/null -w '%{http_code}' http://localhost:808/   # 200

# данные по ВМ
curl "http://localhost:8080/api/v1/history?itemids=2&time_from=0&time_till=9999999999" \
  -H "Authorization: Bearer $TOKEN"
```

---

## 6. Доступ снаружи (облачный firewall)

По умолчанию облачный firewall открывает только SSH (22). Для доступа к фронтенду
из браузера нужно открыть в панели облачного провайдера:

- **808** (TCP) — веб-интерфейс через разрешенный firewall/reverse proxy
- **8080** (TCP) — не открывать наружу без временного allowlist и отдельного обоснования

Адрес frontend назначается эксплуатацией. Не публикуйте публичные IP и credentials в общей
документации; используйте уникальный пароль bootstrap и смените его после настройки.

---

## 7. Замечания и подводные камни

1. **Внутренние IP** — агенты ходят на `10.0.0.7`, а не на публичный IP (firewall).
2. **`docker-compose` vs `docker compose`** — на vm-1 только standalone `docker-compose`.
3. **sudo для docker** — пользователь не в группе `docker`, нужен `sudo`.
4. **Порт 80 занят** — существующий nginx, фронт на 808.
5. **amd64-образы** — собирать с `--platform linux/amd64` (ВМ x86_64).
6. **`JWT_SECRET`** — передавать через защищенное окружение/secret manager, не хранить в git.
7. **Пароль БД** — задавать через защищенное окружение; `omny`/`omny` допустимы только для локального demo.
8. **Backup/restore** — не реализованы в репозитории; до production нужен проверенный restore drill.
9. **TLS/PSK/mTLS** — реализованы (см. `docs_server.md` §6.2): PSK/cert для агентов, mTLS для gRPC. Для включения задайте `tls`/`agent_tls` в конфигах и `profile: production`.
10. **Масштабирование/HA** — реализованы роли `api|worker|all`, worker sharding + leases, NATS cluster (см. `docs_server.md` §8).

---

## 8. Настройка мониторинга через скрипты (runbook)

Вместо ручного создания хостов/элементов используйте идемпотентные скрипты из
`OmnyDeploy/scripts/` (запускать на vm-1):

```bash
# CPU/Mem мониторинг (system.cpu.util, vm.memory.size[pused/used], ...)
BASE=http://localhost:8080 bash scripts/provision_vms.sh

# Low-level discovery файловых систем (vfs.fs.discovery + vfs.fs.size[{#FSNAME},pfree])
BASE=http://localhost:8080 bash scripts/setup_lld.sh
```

Список ВМ задаётся массивом `VMS` в начале каждого скрипта. Скрипты идемпотентны
(повторный запуск не создаёт дублей).

### Шаблоны (templates)

- Создайте шаблон (`POST /templates`), добавьте в него элементы (`POST /items` с
  `template_id`), привяжите к хосту (`POST /hosts/{id}/templates`).
- При привязке элементы шаблона **материализуются** на хост; при отвязке
  (`DELETE /hosts/{id}/templates/{templateid}`) — удаляются.

### LLD (low-level discovery)

- Discovery-элемент `vfs.fs.discovery` (активный, `value_type=1`) возвращает JSON-массив
  `{#FSNAME}`/`{#FSTYPE}`.
- LLD-правило (`POST /lld/rules`) + прототип элемента (`POST /lld/rules/{id}/item-prototypes`
  с `type=7` для активного режима).
- Запуск: `POST /lld/rules/{id}/run` — создаёт элементы из прототипов (макросы `{#FSNAME}`
  раскрываются). После запуска кэш перезагружается, чтобы новые элементы стали видны агентам.
