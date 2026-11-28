# Omny — Агент (omny-agent)

Лёгкий нативный агент, совместимый по протоколу с `zabbix_agent2`.

---

## 1. Режимы работы

| Режим | Порт | Описание |
|-------|------|----------|
| Пассивный | 10050 | Сервер подключается и запрашивает значение по ключу |
| Активный | 10051 | Агент сам подключается к серверу, получает список ключей, шлёт данные |

---

## 2. Архитектура

Агент состоит из:

- **listener** — пассивный режим (порт 10050), JSON + plain-fallback;
- **scheduler** — активный режим (порт 10051), handshake `active checks` → `agent data`;
- **plugin registry** — in-process реестр плагинов, диспетчеризация ключей.

---

## 3. Плагины и ключи

| Плагин | Ключи |
|--------|-------|
| Agent | `agent.ping`, `agent.version`, `agent.hostname` |
| System | `system.hostname`, `system.uname`, `system.uptime`, `system.cpu.count`, `system.cpu.util` |
| Memory | `vm.memory.size[total/available/used/pused]` |
| VFS | `vfs.fs.size[<path>,total/free/used/pfree]` |
| Discovery | `vfs.fs.discovery` (JSON-массив `{#FSNAME}`/`{#FSTYPE}`) |
| Proc | `proc.num[<name>]` |

Платформенные метрики реализованы для Linux (`/proc`) и macOS (sysctl).

---

## 4. Конфигурация (YAML)

```yaml
Server: "10.42.0.11"              # кто может опрашивать (пассивный режим)
ServerActive: "10.42.0.11:10051"  # куда слать активные данные
Hostname: "omny-agent-vm-1"
HostMetadata: "linux ubuntu"    # для авторегистрации
ListenPort: 10050
Timeout: 3
AllowKey: []                    # опционально: разрешённые ключи
DenyKey: []                     # опционально: запрещённые ключи

# TLS/PSK (совместимо с Zabbix-именами)
TLSConnect: psk                 # unencrypted | psk | cert (активный режим)
TLSAccept: psk                  # unencrypted | psk | cert (пассивный режим)
TLSPSKIdentity: "omny-agent-01"
TLSPSKFile: "/run/secrets/omny-psk"   # или TLSPSKEnv: "OMNY_PSK_SECRET"
TLSCertFile: "/etc/omny/agent.crt"   # для режима cert
TLSKeyFile: "/etc/omny/agent.key"
TLSCAFile: "/etc/omny/ca.crt"

# Логи ВМ (опционально, только активный режим)
Logs:
  Enabled: true
  Sources:
    - Name: "auth"              # вид/тип лога
      Path: "/var/log/auth.log"
    - Name: "syslog"
      Path: "/var/log/syslog"
```

## 4.1 TLS/PSK

- `TLSConnect`/`TLSAccept` — режимы `unencrypted` | `psk` | `cert`.
- PSK-секрет задаётся **ссылкой** (`TLSPSKFile`/`TLSPSKEnv`), а не plaintext.
- PSK-идентификатор и hex-секрет совместимы с форматом Zabbix; транспорт —
  TLS с детерминированным сертификатом, выведенным из PSK (взаимная аутентификация).
- `Profile: production` требует `TLSConnect`/`TLSAccept` = `psk`/`cert`.

## 4.2 Логи ВМ

- `Logs.Enabled` — включить/выключить передачу логов.
- `Logs.Sources` — список источников: `Name` (вид лога) + `Path` (путь к файлу).
- Агент читает **только новые** строки (семантика `tail -F`), переживает ротацию
  (`logrotate`), определяет severity по ключевым словам (`ERROR`/`WARN`/`DEBUG`/`CRIT`).
- Логи шлются в активном режиме на `ServerActive` запросом `"log data"`.
- Требуется `ServerActive` (passive-only агент логи не шлёт).

---

## 5. Сборка

Один статический бинарник на платформу:

```bash
GOOS=linux GOARCH=amd64 CGO_ENABLED=0 go build -o omny-agent ./cmd/omny-agent
```

Поддерживаются Linux (amd64/arm64) и macOS.

---

## 6. Что ещё не реализовано

Плагины интеграций (postgres/mysql/redis/docker/kubernetes), лог-мониторинг
(`log[...]`/`logrt[...]`) — см. [issue/](issue/).
