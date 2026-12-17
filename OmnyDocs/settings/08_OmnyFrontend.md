# Настройка OmnyFrontend

Веб-интерфейс (React + Vite + Tailwind).

## Локально (демо)

```bash
cd Omny/OmnyFrontend
npm ci
OMNY_SERVER_ORIGIN=http://localhost:8080 OMNY_LOGS_ORIGIN=http://127.0.0.1:8083 npm run dev
```

Открыть `http://localhost:5173`. Vite принимает два разных HTTP(S) origin без пути, учётных данных, параметров или фрагмента. Завершающий слеш допустим. После изменения переменных перезапустите Vite.

## На сервере (production)

Сборка статики и раздача через nginx:

```bash
cd Omny/OmnyFrontend
npm run build   # -> dist/
```

Для запуска контейнера задайте в `OMNY_NETWORK` имя сети, в которой доступны оба API.

```bash
docker build -t omny-frontend .
docker run -d --network "$OMNY_NETWORK" -e OMNY_SERVER_ADDRESS=omny-server:8080 \
  -e OMNY_LOGS_ADDRESS=omny-logs:8080 -p 80:80 omny-frontend
```

nginx принимает адреса в формате `имя:порт` или `IPv4:порт`. Оба пути `/api/v1/logs` и `/api/v1/logs/` передаются в OmnyLogs как `/api/v1/logs` с исходными параметрами. Остальной API и `/ws` идут в OmnyServer. Внешний прокси должен разделять пути так же.

Базовый Compose оставляет чтение выключенным. Дополнительный файл для журналов задаёт `omny-logs:8080`. В production overlay это значение применяется и при пустой переменной на хосте. Helm передаёт адрес только при `logs.enabled=true` и `logs.directReads=true`.

Если адрес журналов отсутствует, некорректен или совпадает с адресом Server, frontend возвращает HTTP 503 без отправки запроса. Пример ответа

```json
{"error":{"code":"logs_unavailable","message":"Logs service unavailable"}}
```

Проверьте назначение, DNS и доступность OmnyLogs. Проверка адресов не выявляет разные DNS-алиасы одного сервиса. При изменении окружения пересоздайте контейнер. После восстановления нажмите «Повторить», чтобы сохранить фильтр и страницу. Только успешный ответ без записей означает пустую выборку.

## Локализация

- `react-i18next`, переводы `src/locales/ru.ts`/`en.ts`.
- **Язык по умолчанию — русский** (`lng: 'ru'`, `fallbackLng: 'ru'`).
- Переключатель языка в sidebar (`Layout.tsx`), выбор сохраняется в `localStorage` (`omny-lang`).
