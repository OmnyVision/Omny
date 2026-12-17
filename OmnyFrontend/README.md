# OmnyFrontend

Веб-интерфейс Omny. React + TypeScript + Vite + Tailwind CSS.

## Реализовано

- Каркас SPA (Vite + React + TS + Tailwind CSS v4), React Router.
- REST-клиент (`/api/v1` с проксированием через Vite).
- WebSocket-клиент (`/ws`) — заглушка для realtime.
- Экраны: **Hosts** (список + создание + удаление), **Latest data** (элементы с фильтром по хосту), **History** (SVG-график + таблица), **Problems** (заглушка).
- SVG-график без внешних зависимостей (uPlot — опционально позже).

## Запуск

```bash
nvm install
nvm use
node --version
npm --version
npm ci
OMNY_SERVER_ORIGIN=http://localhost:8080 OMNY_LOGS_ORIGIN=http://127.0.0.1:8083 npm run dev
npm run build     # сборка в dist/
```

Для разработки поддерживается Node.js 22.x. Точная версия для CI задаётся в `.nvmrc` и сверяется на стадии сборки Alpine. При обновлении patch-версии измените `.nvmrc` и тег `node:<версия>-alpine` в Dockerfile, выполните чистую установку и обе сборки. Если меняется диапазон `engines.node`, синхронизируйте корневую запись lockfile командой `npm install --package-lock-only` на выбранной версии Node.js. Проект включает `engine-strict` через `.npmrc`.

Для проверки на рабочей машине выполните `npm run lint`, `npm test` и `npm run build`. Для Alpine выполните `docker build --no-cache --progress=plain -t omny-frontend:ci .`. Локальный браузерный тест открывает страницу входа в собранном образе и проверяет переключение языка с русского на английский и сохранение выбора после обновления страницы. Браузерный тест написан на Go и управляет Chrome через ChromeDriver. Запрос периодов времени в этом тесте использует тестовые данные. При работающих контейнере и ChromeDriver тест запускается командой `FRONTEND_URL=http://127.0.0.1:18080 go test -v verify/browser_test.go`.

## Чтение журналов ВМ

Vite и nginx направляют `/api/v1/logs` и `/api/v1/logs/` только в OmnyLogs. Остальной API и WebSocket обслуживает OmnyServer. Для проверки из корня репозитория после `npm ci` и `npm run build` в OmnyFrontend выполните

```bash
docker build -t omny-frontend:is32 OmnyFrontend
node OmnyFrontend/verify/log-routing.mjs
```

Команда проверяет Vite, preview и nginx с двумя временными HTTP-приёмниками. Другой тег задаётся через `FRONTEND_IMAGE`. Для запуска в сети обоих сервисов укажите её имя в `OMNY_NETWORK`.

```bash
docker run --network "$OMNY_NETWORK" -p 127.0.0.1:8081:80 \
  -e OMNY_SERVER_ADDRESS=omny-server:8080 -e OMNY_LOGS_ADDRESS=omny-logs:8080 omny-frontend:is32
```

При отключённом маршруте интерфейс получает HTTP 503 с кодом `logs_unavailable`. Исправьте адрес, перезапустите Vite или пересоздайте контейнер с новым окружением и нажмите «Повторить». [Настройка Compose и Helm](../OmnyDocs/settings/08_OmnyFrontend.md)

## Что дальше

Аутентификация/RBAC, дашборды и виджеты, карты сети, отчёты/SLA, темы,
realtime-обновления через WebSocket, экраны конфигурации (триггеры, действия).

Статус: ядро реализовано. Задача: `../OmnyDocs/task/6.task_OmnyFrontend.md`
