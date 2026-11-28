# Omny — Прокси (omny-proxy)

Сервис распределённого сбора данных для удалённых сетей.

---

## 1. Назначение

`omny-proxy` собирает данные локально, буферизует их при потере связи и передаёт на
`omny-server`. Выступает «сервером» для агентов в своей сети.

---

## 2. Режимы работы

| Режим | Описание |
|-------|----------|
| Активный | прокси сам подключается к `omny-server` по gRPC (рекомендуется) |
| Пассивный | зарезервировано |

---

## 3. Компоненты

- **trapper** — приём активных данных от агентов (`agent data`, `sender data`);
- **poller** — пассивный опрос агентов (по конфигурации с сервера);
- **spool** — файловый буфер (newline-delimited), переживает рестарт;
- **sender** — gRPC `ProxyService.SendData` (streaming) + `GetConfig`, ack.

---

## 4. Буферизация (spool)

- значения сохраняются локально в файл;
- при недоступности сервера данные копятся;
- при восстановлении — отправляются пакетами и очищаются после ack (at-least-once);
- повреждённые сегменты изолируются (`PeekValid`) и не блокируют очередь.

## 4.1 Observability

Метрики прокси доступны по `GET /status` (JSON):

| Поле | Описание |
|------|----------|
| `queue` | длина очереди spool |
| `spool_bytes` | размер spool-файла |
| `oldest_age_sec` | возраст самой старой записи |
| `send_failures` | число неудачных отправок |
| `last_success` | время последней успешной отправки |
| `config_id` | текущая версия конфигурации |

## 4.2 Config versioning и двусторонний active checks

- `config_id` — стабильный хеш конфигурации; при расхождении proxy перестраивает
  список активных проверок.
- Trapper отдаёт агентам список активных проверок (`active checks`) из конфигурации,
  полученной через `GetConfig` (двусторонний обмен).

---

## 5. Протокол с сервером

gRPC: `GetConfig` (получение конфигурации) и `SendData` (поток данных с ack).

---

## 6. Конфигурация

```yaml
mode: active
server: "omny-server:9090"   # gRPC
trapper_listen: ":10052"
spool:
  path: "/var/lib/omny-proxy/spool.dat"
  max_size_mb: 1024
  flush_interval: "5s"

tls:
  mode: cert                  # mTLS для gRPC к omny-server
  cert_file: "/etc/omny/proxy.crt"
  key_file: "/etc/omny/proxy.key"
  ca_file: "/etc/omny/ca.crt"
  server_name: "omny-server"
```

## 6.1 mTLS

- `tls.mode: cert` включает взаимный TLS для gRPC `ProxyService`.
- Сертификат/ключ/CA задаются путями; секреты не хранятся в конфиге plaintext.
- `profile: production` требует `tls.mode` = `psk`/`cert`.

---

## 7. Что ещё не реализовано

JSON-протокол совместимости с Zabbix Proxy, internal-элементы
`omny[proxy,queue]` — см. [issue/](issue/).
