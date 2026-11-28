# OmnyFrontend — структура кода

React + TypeScript + Vite + Tailwind CSS.

## Каталоги

```
OmnyFrontend/
├── src/
│   ├── api/
│   │   ├── client.ts            # REST-клиент (/api/v1)
│   │   └── ws.ts                # WebSocket-клиент
│   ├── components/
│   │   ├── Layout.tsx           # навигация (Monitoring/System) + logout
│   │   ├── LineChart.tsx        # SVG-график
│   │   ├── States.tsx           # Loading/Empty/Error
│   │   ├── Toast.tsx            # уведомления
│   │   └── monitoring/
│   │       ├── Badges.tsx       # FreshnessBadge / AvailabilityBadge
│   │       └── RealtimeStatus.tsx # Live/Reconnecting/Polling
│   ├── hooks/
│   │   └── useWebSocket.ts      # realtime-хук
│   ├── pages/
│   │   ├── Login.tsx
│   │   ├── Overview.tsx         # fleet summary (freshness/availability)
│   │   ├── Hosts.tsx            # VM inventory (фильтры, saved views)
│   │   ├── HostDetail.tsx       # графики метрик
│   │   ├── Problems.tsx         # очередь проблем + ack
│   │   ├── Templates.tsx        # шаблоны: наследование, макросы, версии
│   │   ├── Actions.tsx          # действия алертинга
│   │   ├── MediaTypes.tsx       # медиа-типы (webhook/smtp/script)
│   │   ├── Maintenance.tsx      # окна обслуживания
│   │   └── Alerts.tsx           # история доставки уведомлений
│   ├── store/
│   │   └── theme.ts             # тёмная/светлая тема
│   ├── utils/
│   │   ├── formatters.ts        # formatBytes/formatUptime/formatRelativeTime
│   │   └── toast.ts             # pub/sub тостов
│   ├── App.tsx                  # роутинг
│   ├── main.tsx
│   ├── types.ts                 # TypeScript-типы
│   └── index.css
├── index.html
├── vite.config.ts               # прокси /api, /ws
├── nginx.conf                   # production-раздача
├── Dockerfile
└── package.json
```

## Маршруты

- `/login` — вход (JWT).
- `/overview` — сводка fleet.
- `/vms`, `/vms/:id` — инвентарь VM и детали.
- `/problems` — проблемы.
- `/templates` — шаблоны.
- `/actions`, `/media-types`, `/maintenance`, `/alerts` — алертинг.
- Редиректы: `/` → `/overview`, `/hosts` → `/vms`, `/hosts/:id` → `/vms/:id`.

## Ключевые компоненты

- **api.client** — обёртка над fetch, обработка ошибок, JWT, нормализация `{result}`.
- **useWebSocket** — подписка на каналы realtime.
- **theme** — переключение темы (localStorage).
- **monitoring/Badges** — бейджи freshness/availability.
