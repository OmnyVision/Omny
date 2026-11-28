# Настройка OmnyAgent

Агент устанавливается на каждый мониторимый хост.

## Локально (демо)

Конфигурация `omny-agent.yaml`:

```yaml
Server: "127.0.0.1"          # кто может опрашивать (пассивный режим); не используйте 0.0.0.0/0 в production
ServerActive: "127.0.0.1:10051"  # куда слать активные данные
Hostname: "demo-host"
HostMetadata: "linux demo"
ListenPort: 10050
HealthListen: ":10055"   # HTTP health/readiness
Timeout: 3
```

Запуск:

```bash
cd Omny/OmnyAgent
CGO_ENABLED=1 go build -o omny-agent ./cmd/omny-agent
./omny-agent -config omny-agent.yaml
```

Проверка: `printf '{"request":"agent.ping"}\n' | nc localhost 10050` → `{"response":"1"}`.

Health-эндпоинты:

- `GET /healthz` — liveness (процесс жив);
- `GET /readyz` — readiness: пассивный listener принимает соединения (TCP-проверка порта `ListenPort`).

`HealthListen` — адрес HTTP health/readiness сервера (по умолчанию `:10055`).

## На сервере (production)

- `Server` — список IP/имён `omny-server`/`omny-proxy`, которым разрешено опрашивать; ограничьте allowlist и не публикуйте 10050 наружу.
- `ServerActive` — адрес сервера/прокси для активных проверок.
- `Hostname` — уникальное имя хоста (для авторегистрации).
- `HostMetadata` — метаданные для авторегистрации (`linux nginx`).
- `AllowKey`/`DenyKey` — ограничение доступных ключей.
- `HealthListen` — HTTP health/readiness (liveness `/healthz`, readiness `/readyz` проверяет порт `ListenPort`).
- **TLS/PSK** — реализованы: `TLSConnect`/`TLSAccept` (`unencrypted`|`omny_psk`|`cert`), `TLSPSKIdentity` + `TLSPSKFile`/`TLSPSKEnv` (секрет через ссылку), `TLSCertFile`/`TLSKeyFile`/`TLSCAFile`. `Profile: production` требует `omny_psk`/`cert`.
- Запуск под непривилегированным пользователем, systemd-юнит.

```bash
docker build -f OmnyAgent/Dockerfile -t omny-agent .
docker run -d --network host \
  -v /etc/omny/omny-agent.yaml:/etc/omny/omny-agent.yaml:ro \
  omny-agent -config /etc/omny/omny-agent.yaml
```

Пакеты: deb/rpm + systemd-юнит (см. issue_02).

## Очередь активного агента

`QueueDir` задаёт постоянный каталог SQLite. По умолчанию это `/var/lib/omny-agent`. Пользователю процесса нужна запись в каталог. Оба Compose подключают том `agent-data` и каталог журналов `/var/log` с доступом на чтение.

`QueueBytes` по умолчанию равен 268435456. Размер ожидающей очереди считается по байтам сериализованных сообщений. Отдельная квота того же размера применяется к отклонениям и учитывает исходный JSON и байты UTF-8 причины отказа. При заполнении обеих квот учитываемые данные занимают до `2 × QueueBytes` (512 МиБ при настройках по умолчанию). SQLite также использует место под индексы, позиции и журнал транзакций. Метрики очереди доступны на `/status` активного агента.
