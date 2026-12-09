# Настройка OmnyFrontend

Веб-интерфейс (React + Vite + Tailwind).

## Локально (демо)

```bash
cd Omny/OmnyFrontend
npm install
npm run dev   # dev-сервер на :5173, прокси /api -> localhost:8080
```

Открыть `http://localhost:5173`. Для раздельных сервисов задайте Vite переменные `OMNY_SERVER_ORIGIN` и `OMNY_LOGS_ORIGIN` с полными HTTP-адресами.

## На сервере (production)

Сборка статики и раздача через nginx:

```bash
cd Omny/OmnyFrontend
npm run build   # -> dist/
```

Для запуска контейнера задайте в `OMNY_NETWORK` имя сети, в которой доступны оба API.

```bash
docker build -t omny-frontend .
docker run -d --network "$OMNY_NETWORK" -e OMNY_LOGS_ADDRESS=omny-logs:8080 -p 80:80 omny-frontend
```

`nginx.conf` проксирует:
- `/api/v1/logs` → `OMNY_LOGS_ADDRESS` (в production Compose по умолчанию `omny-logs:8080`). При самостоятельном запуске укажите адрес явно.
- Остальные пути `/api/` → `omny-server:8080`
- `/ws` → `omny-server:8080` (WebSocket)

При раздаче через внешний nginx настройте такое же разделение маршрутов.

## Локализация

- `react-i18next`, переводы `src/locales/ru.ts`/`en.ts`.
- **Язык по умолчанию — русский** (`lng: 'ru'`, `fallbackLng: 'ru'`).
- Переключатель языка в sidebar (`Layout.tsx`), выбор сохраняется в `localStorage` (`omny-lang`).
