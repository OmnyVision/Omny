# OmnyWebservice

OmnyWebservice запрашивает хосты через REST API OmnyServer и формирует PDF-отчёт.

## Запуск на стенде

Укажите адрес API в [omny-webservice.yaml](../OmnyDeploy/config/omny-webservice.yaml). Для сети Compose оставьте `server_url: http://omny-server:8080`. Подготовьте [окружение Compose](../OmnyDeploy/README.md#быстрый-старт) и выполните из корня репозитория

```sh
cd OmnyDeploy
docker compose up -d --build omny-webservice
docker compose ps omny-webservice
```

## Локальный запуск

Запустите OmnyServer на порту 8080. Сохраните параметры отчёта в `$HOME/.omny/webservice.yaml`.

```yaml
listen: ":8081"
server_url: "http://localhost:8080"
report:
  allow_anonymous: false
  timeout: 30s
  max_hosts: 10000
  max_pages: 200
  max_bytes: 33554432
  max_pdf_pages: 2000
```

По умолчанию отчёт требует Bearer пользователя. Для установки с открытым API ядра можно явно включить `report.allow_anonymous`. Защищённое ядро продолжит проверять доступ. Параметры выборки, лимиты и статусы ответа описаны в [контракте отчёта](../OmnyDocs/api/services.md#omnywebservice--отчёт-по-хостам).

```sh
cd OmnyWebservice
go run ./cmd/omny-webservice -config "$HOME/.omny/webservice.yaml"
```

## Получение отчёта

Получите токен через [API OmnyServer](../OmnyDocs/docs_api.md) и сохраните его в переменной `OMNY_TOKEN`. В другом терминале выполните

```sh
curl -fsS http://127.0.0.1:8081/readyz
curl -fsS -H "Authorization: Bearer $OMNY_TOKEN" \
  http://127.0.0.1:8081/reports/hosts -o hosts.pdf
```

Успешный запрос возвращает HTTP 200 и документ PDF со списком хостов. Без действующего токена при включённой авторизации сервис возвращает HTTP 401.

## Проверка

```bash
gofmt -l . && go vet ./... && go test ./...
```
