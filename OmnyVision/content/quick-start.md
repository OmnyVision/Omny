# Быстрый старт

За этот сеанс вы запустите Omny, войдёте в интерфейс и получите первое значение от агента в составе тестового стека.

## 1. Подготовьте исходники

Для локальной сборки нужны Docker с Compose и рабочие копии компонентов Omny в соседних каталогах. В корне должны находиться `OmnyDeploy`, `OmnyServer`, `OmnyFrontend`, `OmnyAgent`, `OmnyProxy`, `OmnyGateway`, `OmnyWebservice`, `OmnyPkg` и `OmnyProto`. Команды далее выполняйте из корня исходников Omny.

## 2. Настройте Docker Compose

```bash
cd OmnyDeploy
cp -n .env.example .env
openssl rand -hex 32
```

Откройте `OmnyDeploy/.env`. В `POSTGRES_PASSWORD` впишите отдельный пароль для базы, а в `JWT_SECRET` вставьте значение, которое вывела команда `openssl`. Остальные значения можно оставить из примера. Для тестового стенда по умолчанию интерфейс доступен на порту `808`, API — на `8080`. Не публикуйте тестовый стек в интернет.

```bash
docker compose config -q
docker compose up -d --build
docker compose ps
curl -fsS http://localhost:8080/readyz
```

Если сервер ещё не готов, проверьте `docker compose logs --tail=100 omny-server postgres nats` и повторите проверку.

## 3. Создайте первого администратора

На чистом стенде выполните запрос ниже один раз. Замените `REPLACE_WITH_YOUR_PASSWORD` собственным паролем. Если в пароле есть кавычки или обратные слеши, экранируйте их по правилам JSON.

```bash
curl -fsS -X POST http://localhost:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"REPLACE_WITH_YOUR_PASSWORD","role":"admin"}'
```

Откройте [веб-интерфейс стенда](http://localhost:808) и войдите с именем `admin` и этим паролем. Если изменили `FRONTEND_PORT`, используйте указанный вами порт.

## 4. Подключите первую метрику

В Compose уже есть OmnyAgent с `Hostname: omny-self`, который обращается к `omny-server:10051`. Добавьте хост с точным именем `omny-self` и активный элемент `agent.ping`. Ниже показан вариант через API. Для команд потребуются `jq` и пароль из предыдущего шага.

```bash
API=http://localhost:8080/api/v1
printf 'Пароль администратора: '
stty -echo
IFS= read -r OMNY_PASSWORD
stty echo
printf '\n'
TOKEN=$(printf '%s' "$OMNY_PASSWORD" |
  jq -Rs '{username:"admin",password:.}' |
  curl -fsS "$API/auth/login" -H 'Content-Type: application/json' --data-binary @- |
  jq -er '.result.token')
unset OMNY_PASSWORD

HOST_ID=$(curl -fsS "$API/hosts" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d '{"name":"omny-self","visible_name":"omny-self","status":0}' |
  jq -er '.result.hostid')

curl -fsS "$API/items" \
  -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
  -d "{\"hostid\":$HOST_ID,\"type\":7,\"name\":\"Agent ping\",\"key\":\"agent.ping\",\"value_type\":3,\"delay\":\"30\"}"
unset TOKEN
```

Если узел уже существует, возьмите его ID из списка хостов вместо повторного создания. `type: 7` означает активную проверку, `value_type: 3` — беззнаковое целое, а `delay: "30"` — интервал в секундах.

Откройте карточку `omny-self` в разделе ВМ и найдите значение `agent.ping`. После того как агент обновит список активных проверок, ожидаемое значение — `1`. Если данных нет, сравните имя хоста с `Hostname`, проверьте тип элемента, затем посмотрите `docker compose logs --tail=100 omny-agent omny-server`.

## 5. Подключите внешний узел

На машине с активным агентом задайте `ServerActive` равным адресу OmnyServer и порту `10051`, доступным с этой машины. Для пассивных проверок укажите в `Server` адреса разрешённых сборщиков, а на стороне Omny задайте адрес узла и порт агента `10050`. Имя активного узла в Omny должно совпадать с `Hostname`. Примените конфигурацию и проверьте поступление данных на одном узле, затем подключайте остальные.

- [Настройка OmnyAgent](settings/03_OmnyAgent.md)
- [Работа с агентами Zabbix](docs_agent_protocol.md)
- [Развёртывание на ВМ](settings/09_OmnyDeploy_VM.md)
- [Шаблоны и оповещения](settings/10_Alerting_Templates.md)

Чтобы остановить локальный стенд с сохранением данных, выполните `docker compose down` из `OmnyDeploy`.
