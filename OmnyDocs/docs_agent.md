# Omny — Агент (omny-agent)

Нативный агент Omny. Результаты транспортных проверок приведены в [матрице совместимости](docs_agent_protocol.md#8-форматы-и-совместимость).

---

## 1. Режимы работы

| Режим | Порт | Описание |
|-------|------|----------|
| Пассивный | 10050 внутри [сети Compose](../OmnyDeploy/README.md#доступ-к-агенту) или на отдельном узле | Сервер подключается и запрашивает значение по ключу |
| Активный | 10051 | Агент сам подключается к серверу, получает список ключей, шлёт данные |

---

## 2. Архитектура

Для файловых журналов см. [ротацию, диагностику и откат](settings/03_OmnyAgent.md#ротация-и-обновление-агента).

Агент состоит из:

- **listener** — пассивный режим (порт 10050), JSON + plain-fallback;
- **scheduler** — активный режим (порт 10051), handshake `active checks` → `agent data`;
- **plugin registry** — in-process реестр плагинов, диспетчеризация ключей.

Планировщик обновляет расписание каждые 120 секунд и обслуживает до четырёх активных заданий одновременно. Для каждого вызова действует отдельный `Timeout` в секундах (по умолчанию 3). Реестр ограничивает каждую регистрацию восемью вызовами для обоих режимов вместе. Если плагин игнорирует отмену, агент отбрасывает поздний ответ и удерживает место до выхода плагина. См. [настройки](settings/03_OmnyAgent.md) и [сводку пропусков](../OmnyAgent/README.md#диагностика).

---

## 3. Плагины и ключи

| Плагин | Ключи |
|--------|-------|
| Agent | `agent.ping`, `agent.version`, `agent.hostname` и [диагностические ключи](api/services.md#ключи-агента) |
| System | `system.hostname`, `system.uname`, `system.uptime`, `system.cpu.count`, `system.cpu.util` |
| Memory | `vm.memory.size[total/available/used/pused]` |
| VFS | `vfs.fs.size[<path>,total/free/used/pfree]` |
| Discovery | `vfs.fs.discovery` (JSON-массив `{#FSNAME}`/`{#FSTYPE}`) |
| Proc | `proc.num[<name>]` |

Платформенные метрики реализованы для Linux (`/proc`) и macOS (sysctl).

---

## 4. Конфигурация (YAML)

```yaml
Server: "10.20.0.10"              # кто может опрашивать (пассивный режим)
ServerActive: "10.20.0.10:10051"  # куда слать активные данные
Hostname: "agent-01"
HostMetadata: "linux ubuntu"    # для авторегистрации
ListenPort: 10050
Timeout: 3
AllowKey: []                    # опционально: разрешённые ключи
DenyKey: []                     # опционально: запрещённые ключи

# TLS с сертификатом Omny из общего секрета
TLSConnect: omny_psk                 # unencrypted | omny_psk | cert (активный режим)
TLSAccept: omny_psk                  # unencrypted | omny_psk | cert (пассивный режим)
TLSPSKIdentity: "omny-agent-01"
TLSPSKFile: "/run/secrets/omny-psk"   # или TLSPSKEnv: "OMNY_PSK_SECRET"
TLSCertFile: "/etc/omny/agent.crt"   # для режима cert
TLSKeyFile: "/etc/omny/agent.key"
TLSCAFile: "/etc/omny/ca.crt"

# Логи ВМ (опционально, только активный режим)
Logs:
  Enabled: false                # включить после настройки доставки и ACK
  Sources:
    - Name: "auth"              # вид/тип лога
      Path: "/var/log/auth.log"
    - Name: "syslog"
      Path: "/var/log/syslog"
```

## 4.1 TLS/PSK

- `TLSConnect`/`TLSAccept` — режимы `unencrypted` | `omny_psk` | `cert`.
- PSK-секрет задаётся **ссылкой** (`TLSPSKFile`/`TLSPSKEnv`), а не plaintext.
- PSK-идентификатор и hex-секрет совместимы с форматом Zabbix; транспорт —
  TLS с детерминированным сертификатом, выведенным из PSK (взаимная аутентификация).
- `Profile: production` требует `TLSConnect`/`TLSAccept` = `omny_psk`/`cert`.

## 4.2 Логи ВМ

- `Logs.Enabled` управляет чтением новых строк. При выключенном сборе активный планировщик продолжает доставку сохранённых записей.
- `Logs.Sources` — список источников: `Name` (вид лога) + `Path` (путь к файлу).
- Агент читает **только новые** строки (семантика `tail -F`), переживает ротацию
  (`logrotate`), определяет severity по ключевым словам (`ERROR`/`WARN`/`DEBUG`/`CRIT`).
- Для прямой доставки агент отправляет `log data` на согласованный с сервером `Logs.Address` по mTLS. При обоих ACK и пустом `logs_address` получателем служит OmnyProxy на `ServerActive`. При несовпадении прямого адреса агент сохраняет логи в SQLite и продолжает отправлять метрики. После перезапуска он сверяет сохранённое назначение с текущим YAML. [Настройка OmnyLogs](settings/11_OmnyLogs.md)
- В общей SQLite-очереди четверть лимита с округлением вверх зарезервирована для метрик. Временная нехватка места ставит чтение конкретного файла на паузу с сохранением смещения. [Диагностика и восстановление](settings/03_OmnyAgent.md)
- Требуется `ServerActive` (passive-only агент логи не шлёт).

---

## 5. Сборка

Для статической сборки под Linux amd64 установите C-компилятор для целевой платформы (в примере — x86_64-linux-musl-gcc).

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=1 CC=x86_64-linux-musl-gcc \
  go build -tags "netgo osusergo sqlite_omit_load_extension" -ldflags="-linkmode external -extldflags -static" -o omny-agent ./cmd/omny-agent
```

Поддерживаются Linux (amd64/arm64) и macOS.

---

## 6. Что ещё не реализовано

Плагины интеграций (postgres/mysql/redis/docker/kubernetes), лог-мониторинг
(`log[...]`/`logrt[...]`).
