# Omny — LLD, Preprocessing, Безопасность, Proxy, XML import, Масштабирование/HA

**Дата:** 2026-11-18
**Номер:** 07

Крупный релиз: low-level discovery, полная предобработка значений, безопасность
(TLS/PSK/mTLS), observability прокси, идемпотентность, XML-импорт шаблонов и
масштабирование/HA (роли, worker sharding, leases).

---

## 1. Low-Level Discovery (LLD)

`internal/lld` — pipeline: discovery item → JSON → макросы → фильтры → overrides →
материализация → grace period.

- `macros.go` — извлечение/раскрытие `{#MACRO}`, детерминированный `discovery_key`.
- `filter.go` — фильтры (`matches`/`not_matches`/`exists`/`not_exists`) и overrides.
- `engine.go` — материализация items/triggers + grace period.

### Модель данных (миграции `00020`, `00021`)

`item_prototypes`, `trigger_prototypes`, `lld_filters`, `lld_overrides`,
`discovered_objects`, `lld_runs`, `lld_rule.grace_period` + timestamps.

### Идемпотентность

- `discovery_key = hash(macro_values)` — повторный запуск не создаёт дублей.
- Исчезнувший объект → `stale`, удаляется после grace period (по умолчанию 30 мин).

### API и UI

- `GET/POST /lld/rules`, `GET/PUT/DELETE /lld/rules/{id}`, `POST /lld/rules/{id}/run`,
  `GET /lld/rules/{id}/runs`, `GET/POST .../item-prototypes|trigger-prototypes|filters|overrides`.
- Страница Discovery.

---

## 2. Preprocessing: полная цепочка шагов

`internal/preproc` — цепочка (нумерация Omny):

| Type | Шаг | Stateful |
|------|-----|----------|
| 0 | multiplier | нет |
| 1 | jsonpath | нет |
| 2 | xml_xpath | нет |
| 3 | trim | нет |
| 4 | regex | нет |
| 5 | delta | да |
| 6 | delta_per_second | да |
| 7 | javascript (goja sandbox) | нет |
| 8 | prometheus | нет |
| 9 | throttling | да |
| 10 | validation | нет |
| 11 | fallback | нет |

- Stateful-шаги хранят состояние в `preprocessing_state` (миграция `00022`) — переживают
  рестарт и реплики.
- JS sandbox: запрещены `eval`/`Function`/`require`/`fs`/`net`/`fetch`, timeout 100 мс.
- Подключено в `poller.Poll`; ошибка классифицируется (`StepError`) и перехватывается `fallback`.

---

## 3. Безопасность: TLS, PSK, mTLS, secret management, rate limit, RBAC

### TLS/PSK/mTLS

`OmnyPkg/protocol/tls.go` — `ServerTLSConfig`/`ClientTLSConfig`:

- режимы `unencrypted` | `psk` | `cert`;
- `cert` — стандартный mTLS (cert/key/CA);
- `psk` — детерминированный Ed25519-сертификат из PSK identity+secret.

Матрица соединений:

| Соединение | Порт | Режим |
|------------|------|-------|
| Agent passive (server → agent) | 10050 | TLS connect (PSK/cert) |
| Agent active (agent → server) | 10051 | TLS accept (PSK/cert) |
| Proxy ↔ server | gRPC 9090 | mTLS |
| Gateway ↔ server | gRPC 9091 | mTLS |

### Secret management

Секреты задаются ссылками (`psk_file`/`psk_env`), не plaintext; не попадают в
API/audit/logs.

### Rate limit + body limit

Token bucket per-user/IP (429) + лимит тела (1 MiB).

### RBAC

Роли `admin`, `security_admin`, `config_admin`, `operator`, `read_only` (+`user`/`guest`).

---

## 4. Proxy observability, идемпотентность, UI локализация

### Proxy

- Spool observability (`Bytes`/`OldestAge`/`PeekValid`) + изоляция повреждённых сегментов.
- Метрики `queue`/`spool_bytes`/`oldest_age_sec`/`send_failures`/`last_success`/`config_id`
  через `GET /status`.
- Стабильный `config_id` + двусторонний active checks (trapper отдаёт active checks).

### Идемпотентность (этап 0)

- Миграция `00023` — unique-индексы `trends(itemid,clock)`, `trends_uint`, `alerts(dedupe_key)`.
- Alerter `FOR UPDATE SKIP LOCKED` + `CreateAlert ON CONFLICT`.
- Trends `ON CONFLICT`; housekeeper/aggregator advisory locks.

### UI локализация (русский по умолчанию)

- `react-i18next`, переводы `src/locales/ru.ts`/`en.ts`, дефолт `lng: 'ru'`,
  переключатель языка, сохранение в `localStorage`.

---

## 5. XML import: IR + compatibility report + dry-run

Общий пакет `omny.dev/pkg/zabbix`:

- разбор XML-экспорта Zabbix + маппинг `ItemType`/`ValueType`/`Priority`/`PreprocessingType`;
- `IR` + `UnsupportedFeature` (object/field/reason/severity/fallback) + `CompatibilityReport`;
- неподдерживаемое маркируется: `error` → skipped, `warning` → fallback.

API:

- `POST /api/v1/templates/validate` — dry-run;
- `POST /api/v1/templates/import` — транзакционный идемпотентный импорт;
- `GET /api/v1/templates/{id}/compatibility` — сохранённый отчёт.

Store: `ImportTemplate` + таблица `template_import_reports` (миграция `00024`).
`OmnyMigrate` переиспользует общий пакет `omny.dev/pkg/zabbix`.

---

## 6. Масштабирование и HA

### Роли (api | worker | all)

- `api` — только REST/gRPC/WebSocket (stateless API-слой);
- `worker` — только фоновые задачи (scheduler/trapper/alerter/trends/housekeeper/discovery);
- `all` — и то, и другое (по умолчанию).

### Worker sharding + leases (динамический rebalancing)

- Шардирование по `hash(host_id) % N == position`, где `N` — число **активных**
  worker'ов, `position` — индекс в отсортированном списке лизингов (duplicate polls = 0).
- Таблица `worker_leases` (миграция `00025`) с fencing tokens:
  `AcquireWorkerLease`/`RenewWorkerLease`/`ListActiveWorkerIDs`.
- **Failover rebalancing**: при падении worker'а его лизинг истекает, хосты
  перераспределяются между оставшимися.

### Синхронизация кэша и fan-out через NATS

- Config sync: `config.reload` (core NATS broadcast) → worker'ы перезагружают кэш.
- Event fan-out: `problems`/`events` → api-реплики пересылают WebSocket-клиентам.

### Deployment profiles

`deployment_profile`: `single`=1, `standard`=3, `large`=8 (явный `worker_count` не перезаписывается).

### NATS cluster

`nats.url` принимает список адресов через запятую.

---

## Проверка

```bash
cd OmnyPkg && go build ./... && go vet ./... && go test ./...
cd OmnyServer && go build ./... && go vet ./... && go test ./...
cd OmnyAgent && go build ./... && go vet ./... && go test ./...
cd OmnyProxy && go build ./... && go vet ./... && go test ./...
cd OmnyGateway && go build ./... && go vet ./... && go test ./...
cd OmnyMigrate && go build ./... && go vet ./... && go test ./...
cd OmnyFrontend && npm run build && npm run lint && npm test
```

Развёрнуто на vm-1 (роль `all` по умолчанию).
