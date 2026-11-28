# Настройка OmnyFrontend

Веб-интерфейс (React + Vite + Tailwind).

## Локально (демо)

```bash
cd Omny/OmnyFrontend
npm install
npm run dev   # dev-сервер на :5173, прокси /api -> localhost:8080
```

Открыть `http://localhost:5173`.

## На сервере (production)

Сборка статики и раздача через nginx (проксирование `/api` и `/ws` на `omny-server`):

```bash
cd Omny/OmnyFrontend
npm run build   # -> dist/
```

Docker:

```bash
docker build -t omny-frontend .
docker run -d -p 80:80 omny-frontend
```

`nginx.conf` проксирует:
- `/api/` → `omny-server:8080`
- `/ws` → `omny-server:8080` (WebSocket)

За CDN/nginx — раздача `dist/`, проксирование на `omny-server`.

## Локализация

- `react-i18next`, переводы `src/locales/ru.ts`/`en.ts`.
- **Язык по умолчанию — русский** (`lng: 'ru'`, `fallbackLng: 'ru'`).
- Переключатель языка в sidebar (`Layout.tsx`), выбор сохраняется в `localStorage` (`omny-lang`).
