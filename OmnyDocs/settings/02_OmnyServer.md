# Настройка OmnyServer (ядро)

## Локально (демо)

Конфигурация `omny-server.yaml` (секреты через переменные окружения):

```yaml
listen: ":8080"          # REST API
grpc_listen: ":9090"     # gRPC (proxy/gateway)
trapper_listen: ":10051" # активные агенты
db:
  dsn: "postgres://${POSTGRES_USER}:${POSTGRES_PASSWORD}@localhost:5432/${POSTGRES_DB}?sslmode=disable"
nats:
  url: "nats://localhost:4222"
  stream: "omny"
jwt_secret: "${JWT_SECRET}"
workers:
  pollers: 10
  preprocessors: 5
  triggers: 5
  alerters: 2
logging:
  level: "info"
  format: "text"

# Масштабирование/HA (опционально)
role: "all"                 # api | worker | all
deployment_profile: "standard"  # single | standard | large
worker_id: 0                # 0-based shard index
worker_count: 3             # total worker shards
```

В Compose `POSTGRES_PASSWORD` и `JWT_SECRET` обязательны и проверяются до запуска. Сам бинарник технически допускает запуск без DSN, но без PostgreSQL не будет полноценной persistence и production-работы; для production PostgreSQL, JWT secret и NATS должны быть настроены.

Запуск:

```bash
cd Omny/OmnyServer
go build -o omny-server ./cmd/omny-server
./omny-server -config omny-server.yaml
```

Проверка: `curl http://localhost:8080/healthz` → `{"status":"ok"}`.

Health/readiness:

- `GET /healthz` — liveness (процесс жив);
- `GET /readyz` — readiness: проверяет готовность зависимостей — PostgreSQL (`pgxpool.Ping`), NATS (`Conn.Status == CONNECTED`) и gRPC listener (TCP-диал). Возвращает 503, пока зависимости не готовы.

**Bootstrap пользователя** (первый запуск, без токена):

```bash
curl -X POST http://localhost:8080/api/v1/users \
  -H 'Content-Type: application/json' \
  -d '{"username":"admin","password":"<password>","role":"admin"}'
```

Далее логин: `POST /api/v1/auth/login` → JWT.

## На сервере (production)

- `jwt_secret` — длинный случайный секрет (не в git, через env/secret-manager).
- `db.dsn` — отдельный пользователь БД с минимальными правами.
- **TLS/PSK/mTLS** — реализованы: `tls` (mTLS для gRPC), `agent_tls` (omny_psk/cert для агентов), `profile: production` отклоняет `unencrypted`. Секреты — через `psk_file`/`psk_env`.
- **Масштабирование/HA** — `role` (api|worker|all), `worker_id`/`worker_count` (шардирование + leases с rebalancing), `deployment_profile`.
- `nats.url` — адрес доступного NATS; поддерживает список адресов через запятую (cluster).
- Helm — минимальный chart для server/frontend и инфраструктуры, не эквивалент полного Compose-стека.
- Включить `/metrics` для Prometheus; production OpenTelemetry backend требует отдельной настройки.

## Порядок инициализации (startup order)

```text
config → logging → store (DB) → bus (NATS) → cache → workers → listeners
```

Каждый этап возвращает ошибку с контекстом; при сбое уже инициализированные компоненты завершаются корректно (graceful shutdown). Настройки секретов — только через `${VAR}`/env, не в YAML.

```bash
docker build -f OmnyServer/Dockerfile -t omny-server .
docker run -d -p 8080:8080 -p 9090:9090 -p 10051:10051 \
  -e OMNY_CONFIG=/etc/omny/omny-server.yaml \
  -v /etc/omny/omny-server.yaml:/etc/omny/omny-server.yaml:ro \
  omny-server
```

## Обновление трендов на PostgreSQL 16 и TimescaleDB 2.16.1

При старте OmnyServer применяет каждый отсутствующий файл миграции по имени, в отдельной транзакции. Версия `00012_timescale_clock` регистрирует часы в схеме установки до создания политик из `00013`. Она применяется и к старым БД, включая базы с уже выполненной `00023_idempotency`. Семь гипертаблиц с политиками сжатия используют `clock bigint` в секундах Unix. Сжатие истории начинается по возрасту данных 604800 секунд, часовых трендов — 2592000 секунд. Политики хранения из `00007` считают возраст создания чанка. У четырёх суточных и недельных таблиц `clock` тоже в секундах, штатных политик Timescale по целочисленному времени у них нет. Ранее настроенную пользователем функцию времени миграция сохраняет. Проверьте, что такая функция возвращает bigint в секундах.

Если `00023` уже есть в журнале, индексы и сжатые тренды остаются на месте. Если её ещё нет, выделите окно обслуживания. Мигратор блокирует чтение и запись обеих таблиц трендов до конца транзакции, распаковывает сжатые чанки, создаёт уникальные индексы и вновь сжимает ранее сжатые чанки. Несжатые чанки остаются несжатыми. Фоновые задания сохраняют свои ID, настройки и расписания.

1. До обновления сделайте резервную копию и восстановите её в отдельную тестовую БД. Подключайтесь с тем же `search_path` и ролью владельца таблиц, что и у приложения. Для оценки окна и запаса диска прогоните обновление на этой копии с сопоставимым объёмом данных. Учтите одновременно распакованные данные, новые индексы, WAL и задержку реплик. На большой БД также проверьте лимит блокировок и таймаут запуска сервиса.
2. Проверьте применённые версии, число сжатых чанков и исторические повторы ключа на копии. Запросы группировки для больших таблиц требуют полного просмотра.

   ```sql
   SELECT version, applied_at FROM schema_migrations
   WHERE version IN ('00012_timescale_clock', '00013_compression', '00023_idempotency');

   SELECT hypertable_name, is_compressed, count(*)
   FROM timescaledb_information.chunks
   WHERE hypertable_schema = current_schema() AND hypertable_name IN ('trends', 'trends_uint')
   GROUP BY hypertable_name, is_compressed;

   SELECT 'trends' AS relation, itemid, clock, count(*) FROM trends
   GROUP BY itemid, clock HAVING count(*) > 1
   UNION ALL
   SELECT 'trends_uint', itemid, clock, count(*) FROM trends_uint
   GROUP BY itemid, clock HAVING count(*) > 1;
   ```

3. При конфликте ключей создание индекса прервёт `00023` и откатит её целиком. Исходные строки сохраняются. Сверьте каждый конфликт с исходной историей или проверенным архивом, сохраните все варианты и восстановите подтверждённый агрегат для ключа на копии. Агрегаты могут перекрываться, поэтому суммирование `num` или выбор строки по физическому адресу может исказить данные. Если авторитетного источника нет, оставьте обновление остановленным до решения владельца данных.
4. На копии запустите новую сборку OmnyServer, проверьте наличие одной строки на ключ и повторите запуск. Сравните с исходным снимком счётчики строк, значения агрегатов, список сжатых чанков и параметры фоновых заданий. Проверьте часы и результат выполнения политик.

   ```sql
   SELECT hypertable_name, column_type, integer_now_func
   FROM timescaledb_information.dimensions
   WHERE hypertable_schema = current_schema() ORDER BY hypertable_name;

   SELECT j.hypertable_name, j.job_id, j.proc_name, j.scheduled,
          j.config, s.last_run_status, s.last_successful_finish
   FROM timescaledb_information.jobs j
   LEFT JOIN timescaledb_information.job_stats s USING (job_id)
   WHERE j.hypertable_schema = current_schema()
     AND j.proc_name IN ('policy_compression', 'policy_retention')
   ORDER BY j.hypertable_name, j.proc_name;
   ```

После регистрации часов фоновые политики снова могут обрабатывать накопившиеся старые чанки. Учитывайте эту работу при оценке нагрузки после запуска. Для БД с журналами ВМ действует отдельная процедура подтверждённого переноса в OmnyLogs перед `00035`. [Перенос и проверка журналов](../../OmnyDeploy/backup/logs-cutover.md)

### Политика снимков OmnyLogs

Для снимков используется существующий защищённый LogsControl и logs_control_fingerprint. Параметр YAML logs_access_epoch задаёт порядок политик. Значение по умолчанию 1 (нулевое поле также означает 1). Перед изменением ingest_sources, agent_log_certificates, привязок сертификатов к proxy ID или служебного pin увеличьте номер, в том числе при возврате к прежним правилам. Установите одинаковые списки и эпоху на всех экземплярах. Сначала выведите старые процессы из балансировки. Первый успешный срез активирует политику в logs_access_authority. Проверьте epoch и generation в БД. Старый номер и другой digest при равном номере блокируют выдачу. Онлайн-методы продолжают использовать конфигурацию своего процесса. Процедура [восстановления](../../OmnyDeploy/backup/README.md#восстановление-снимка-прав) требует отдельного подтверждения версии.
