# Omny — Статус и дорожная карта

Текущее состояние реализации и план дальнейшего развития.

---

## Реализовано

### Ядро мониторинга
- Хосты, элементы данных, шаблоны (CRUD через REST API).
- Scheduler + poller (агенты, simple checks, internal).
- Trapper (активные данные, `zabbix_sender`).
- Запись в `history*`/`trends*` (TimescaleDB).
- Предобработка: multiplier, trim, regex.

### Триггеры и проблемы
- Парсер/вычислитель выражений, функции (last/min/max/avg/sum/count/nodata/change/diff).
- События и проблемы (жизненный цикл OK → PROBLEM → OK), подтверждение.
- Алертинг: действия, медиа-типы (webhook/SMTP/script), уведомления с повторами,
  maintenance-подавление, suppression-правила, макросы `{TRIGGER.NAME}`/`{EVENT.ID}`.

### Обнаружение и шаблоны
- Сетевое обнаружение (TCP-проверки по диапазонам IP).
- Авторегистрация активных агентов (`host_metadata`).
- Шаблоны + привязка к хостам.

### Микросервисы
- `omny-agent` — нативный агент (совместим с `zabbix_agent2`).
- `omny-proxy` — распределённый сбор, буферизация, gRPC.
- `omny-gateway` — JMX (Jolokia) + SNMP traps.
- `omny-webservice` — PDF-отчёты, webhook-интеграции.
- `omny-migrate` — templates/config/history/validate.
- `omny-frontend` — объекты, графики, проблемы.

### Production
- JWT + RBAC (admin/user/guest), аудит.
- NATS JetStream (шина событий).
- gRPC ProxyService.
- Docker-образы, docker-compose, Helm (заготовка).
- Housekeeper + retention-политики.

---

## Не реализовано (бэклог)

См. [issue/](issue/):

- корреляция событий, планировщик эскалаций, полный резолвинг макросов — `issue_01`;
- SNMP/HTTP/SSH/Telnet/IPMI/JMX элементы, calculated/aggregate/dependent, полная
  предобработка, веб-сценарии, логи — `issue_02`;
- LLD и импорт XML-шаблонов — `issue_03`;
- TLS/PSK — `issue_04`;
- mTLS, трейсинг, HA/backup, масштабирование воркеров — `issue_05`.
