# OmnyFrontend

Веб-интерфейс Omny показывает хосты, последние значения, историю, графики, проблемы и журналы ВМ. Для входа нужны имя пользователя и пароль OmnyServer. После авторизации интерфейс использует токен для запросов API.

## Запуск на стенде

В `OmnyDeploy/.env` укажите `FRONTEND_PORT=808`. Базовая конфигурация запускает nginx и OmnyServer. Для вкладки журналов подключите [OmnyLogs](../OmnyLogs/README.md#локальный-запуск). Подготовьте [окружение Compose](../OmnyDeploy/README.md#быстрый-старт) и выполните из корня репозитория

```sh
cd OmnyDeploy
docker compose up -d --build omny-frontend
docker compose ps omny-frontend
```

## Локальный запуск

Запустите OmnyServer и [создайте пользователя](../OmnyDeploy/README.md#первый-запуск). Версия Node.js указана в `.nvmrc`.

```sh
cd OmnyFrontend
nvm install
nvm use
npm ci
OMNY_SERVER_ORIGIN=http://127.0.0.1:8080 \
OMNY_LOGS_ORIGIN=http://127.0.0.1:8083 npm run dev
```

Откройте адрес из вывода Vite, обычно `http://localhost:5173`. На стенде адрес по умолчанию — `http://localhost:808`. После входа откройте «Хосты», выберите хост и проверьте историю его элементов.

## Маршрутизация запросов

Vite принимает полные URL в `OMNY_SERVER_ORIGIN` и `OMNY_LOGS_ORIGIN`. В контейнере nginx задайте адреса без схемы, например `OMNY_SERVER_ADDRESS=omny-server:8080` и `OMNY_LOGS_ADDRESS=omny-logs:8080`.

* Запросы `/api/v1/logs` и `/api/v1/logs/` идут только в OmnyLogs. Остальной API и `/ws` обслуживает OmnyServer.
* Успешный ответ с пустым списком означает, что по фильтру записей нет. HTTP 401 требует повторного входа.
* При отключённом маршруте интерфейс получает HTTP 503 с кодом `logs_unavailable`. Проверьте адрес, перезапустите Vite или пересоздайте контейнер и нажмите «Повторить».

## Проверка и сборка

В каталоге OmnyFrontend выполните `npm run lint`, `npm test` и `npm run build`. Результат сборки находится в `dist/`. Для проверки маршрутов Vite, preview и nginx выполните из корня репозитория

```sh
docker build -t omny-frontend:local OmnyFrontend
FRONTEND_IMAGE=omny-frontend:local node OmnyFrontend/verify/log-routing.mjs
```

[Настройка Compose и Helm](../OmnyDocs/settings/08_OmnyFrontend.md)
