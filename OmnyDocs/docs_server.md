# Omny — Ядро (omny-server)

Центральный сервис Omny: конфигурация, сбор данных, предобработка, триггеры, обнаружение,
REST/gRPC API, RBAC и аудит.

---

## 1. Роль в системе

`omny-server` — «мозг» Omny. Он:

- хранит и обслуживает конфигурацию (через REST API);
- планирует и выполняет сбор данных;
- выполняет предобработку значений;
- вычисляет триггеры и порождает проблемы;
- управляет сетевым обнаружением и housekeeping;
- публикует события в NATS JetStream и WebSocket;
- предоставляет REST/gRPC API.

---

## 2. Внутренние компоненты

### 2.1 Scheduler (планировщик)

Читает элементы данных из in-memory кэша и планирует опросы по `delay`. Поддерживаемые
типы элементов для опроса: агент (пассивный), simple check (TCP-порт), internal.

### 2.2 Poller (сбор данных)

Выполняет пассивные проверки:

- **Zabbix agent / omny-agent** (порт 10050) — JSON + plain-fallback, `ZBX_NOTSUPPORTED`;
- **simple check** — проверка TCP-порта (`net.tcp.port[host,port]`, `net.tcp.service`);
- **internal** — метрики самого Omny (`omny[...]`).

### 2.3 Trapper (приём активных данных)

Слушает порт 10051, принимает:

- `active checks` — запрос списка активных проверок (с авторегистрацией);
- `agent data` — данные от активных агентов;
- `sender data` — значения trapper-элементов.

### 2.3a Журналы ВМ

OmnyServer сообщает агентам и прокси адрес OmnyLogs. Через внутренний LogsControl он проверяет права отправителей, ведёт каталог хостов, сверяет назначения прокси и закрепляет тип за каждым `sample_id` в `sample_owners`. Метрики, включая элементы типа Log в `history_log`, сохраняются в основной БД.

Файловые журналы принимают TCP-порт OmnyLogs для агентов и RPC WriteProxy для прокси. Запрос вкладки хоста `GET /api/v1/logs` фронтенд направляет в OmnyLogs. [Настройка доставки](settings/11_OmnyLogs.md)

### 2.4 Preprocessor (предобработка)

Цепочка шагов применяется в poller к собранному значению до записи в history.
Реализованы шаги (нумерация Omny):

| Type | Шаг | Stateful | Описание |
|------|-----|----------|----------|
| 0 | `multiplier` | нет | умножить на float |
| 1 | `jsonpath` | нет | извлечь значение из JSON (`$.data.cpu`) |
| 2 | `xml_xpath` | нет | извлечь значение из XML (XPath) |
| 3 | `trim` | нет | обрезать пробелы |
| 4 | `regex` | нет | regex replace (Zabbix `\1`) |
| 5 | `delta` | да | разница с предыдущим значением |
| 6 | `delta_per_second` | да | скорость изменения |
| 7 | `javascript` | нет | sandbox JS (goja, без fs/net, timeout 100ms) |
| 8 | `prometheus` | нет | извлечение из Prometheus text |
| 9 | `throttling` | да | подавить частые значения |
| 10 | `validation` | нет | проверка диапазона/типа (`range:min:max`, `regex:...`) |
| 11 | `fallback` | нет | значение по умолчанию при ошибке предыдущего шага |

Stateful-шаги (`delta`, `delta_per_second`, `throttling`) хранят состояние в таблице
`preprocessing_state` (PostgreSQL) — переживают рестарт и реплики. Ошибка шага
классифицируется (`StepError`) и может быть перехвачена `fallback`.
Если шаг одного типа встречается несколько раз, каждая позиция имеет
собственную базу. Например, два шага `delta` для входов 100, 105, 115
сначала вычисляют 100, 5, 10, затем дают 100, −95, 5.

Для счётчика в JSON передавайте целое десятичное число или строку
с цифрами. Например, путь `$.x` для `{"x":9007199254740993}` сохраняет
все цифры до вычисления `delta`. В числовых фильтрах JSONPath целые
литералы также сравниваются без потери точности. Перед отрицательным
литералом ставьте пробел, например `$[?(@.n == -1)].x`. Для дробных
чисел и экспоненциальной записи используется `float64`. Входом должен
быть один JSON-документ.

После обновления первая корректная точка автоматически заменяет
сохранённую базу `NaN`, `+Inf` или `-Inf`. У скорости эта точка даёт 0.
Предыдущие окончательные отказы и уже записанные значения истории
автоматически не пересчитываются.

### Очередь зависимых метрик

Запись истории и постановка прямых зависимостей подтверждаются одной
транзакцией. Каждый процесс `worker` или `all` запускает два обработчика.
Каждый захватывает одно ребро до конца транзакции. Более поздние входы того
же назначения ждут завершения ранних. Остальные назначения независимы.
Обработчик проверяет до восьми готовых по времени работ из индекса
`dependent_ready`. Для каждой он сверяет по `dependent_order`, что это
первый незавершённый вход назначения. Если все кандидаты заблокированы
или ждут предыдущих входов, поиск продолжается по первым работам всех
назначений. Этот резервный поиск зависит от числа активных назначений
и пропускает хвосты отложенных очередей. Блокировка строки действует
до завершения транзакции.
При простое обработчик проверяет очередь раз в секунду. Успешная запись
создаёт обычное задание `ingest_jobs`. Подтверждение входа не означает,
что производная уже готова.

Для проверки замените 1 и 2 на ID родителя и назначения.

```sql
SELECT w.outcome, w.reason, count(*) AS edges,
       max(now()-w.created_at) AS oldest, min(w.available_at) AS next_due
FROM dependent_work w WHERE w.outcome IS NULL
GROUP BY w.outcome,w.reason;

SELECT i.input_id, i.parent_input, i.source_id, i.clock, i.ns,
       w.target_id, w.rule_version, w.attempt, w.outcome, w.reason,
       now()-w.created_at AS age,
       CASE WHEN w.outcome IS NULL THEN w.available_at END AS next_due
FROM dependent_inputs i JOIN dependent_work w USING(input_id)
WHERE i.source_id=1 OR w.target_id=2
ORDER BY i.input_id DESC LIMIT 50;

SELECT i.itemid, i.master_itemid, i.dependent_version, i.status,
       h.status AS host_status, coalesce(i.proxy_id,h.proxyid,0) AS collector,
       s.last_clock
FROM items i LEFT JOIN hosts h USING(hostid) LEFT JOIN item_state s USING(itemid)
WHERE i.itemid IN (1,2);
```

Сначала проверьте время входа в соответствующей таблице истории и
назначения. При отсутствии активной связи вход не попадает в очередь.
`outcome IS NULL` означает ожидание. Если растёт возраст, проверьте роли,
соединения, свободное место и блокировки. При `storage` после отката шага
задержка растёт от 1 до 256 секунд. При потере соединения до фиксации
попытки строка доступна после освобождения блокировки. В журнале
`dependent transaction failed` означает ошибку самой транзакции.
После восстановления БД обработка возобновляется автоматически.

Фильтр `throttling` сохраняет только время принятой точки. Пустая строка
и нулевая секунда допустимы. Если после преобразований результат содержит
нулевой символ, PostgreSQL не может сохранить его в текстовом поле.
Работа завершается с `invalid_value`, изменения состояния откатываются,
и обработчик может перейти к следующей точке.

`stored` означает сохранение результата, `dropped` — фильтрацию,
`changed` — недоступную или изменённую связь. При `invalid_rule` проверьте
шаги и формат входа, при `invalid_value` — выходной тип и диапазон.
Для `cycle`, `depth` и `invalid_source` проверьте цепочку родителей до
физического источника. Исправление конфигурации относится к новым
измерениям. Не обнуляйте итог завершённых заданий вручную.

### 2.5 Trigger engine (вычисление триггеров)

После записи значения пересчитывает связанные триггеры:

- парсер/вычислитель выражений (`{host:item.function(param)} operator constant`);
- функции: `last`, `min`, `max`, `avg`, `sum`, `count`, `nodata`, `change`, `diff`;
- жизненный цикл проблем OK → PROBLEM → OK;
- генерация событий/проблем, подтверждение (ack).

В роли `worker` или `all` при подключённой PostgreSQL один дополнительный обработчик выбирает до 32 разных правил за проход. На попытку отводится 5 секунд. Если суммарное время операций исчерпано, обработчик переходит к следующему правилу. Для записи отсрочки после отката выделяется до секунды. Более новая версия срока при этом сохраняется. Остановка процесса отменяет обход и не назначает новые повторы. На реплику одновременно проверяется одно правило из расписания. При пустой очереди интервал ожидания составляет 250 мс. Это интервал опроса, без гарантии максимального времени реакции. Другая реплика пропускает заблокированное правило. Роль `api` не обрабатывает сроки. Координация через PostgreSQL работает и без NATS.

Оценка временного правила при приёме и по сроку использует одну транзакцию. История читается после блокировки элементов по возрастанию идентификаторов. Событие, открытие или закрытие конкретной проблемы, задание уведомления и следующий срок фиксируются вместе. При открытии сохраняется основной хост. Realtime-публикация выполняется после подтверждения транзакции. При разрыве соединения или аварии клиента актуальное состояние можно перечитать через `/api/v1/problems` и `/api/v1/events`.

Для диагностики смотрите [расписание триггеров](docs_database.md#расписание-триггеров) и поля журнала `triggerid`, `reason`, `failed`, `elapsed`, `lag`, `clock_rollback` события `trigger evaluation`. Задержка `lag` рассчитывается от назначенного срока до выбора задания. Положительное значение `clock_rollback` показывает, насколько локальное время отстаёт от уже использованного для этого правила.

#### Диагностика очереди

Выполните запросы в основной БД с правом чтения. Первая выборка показывает
до 100 самых старых заданий и счётчики по всей очереди. Пустая выборка
означает отсутствие незавершённых заданий на постановку.

```sql
WITH queue AS (
  SELECT eventid, recovery_of, CASE WHEN planned THEN 'enqueue' ELSE 'plan' END AS stage,
         attempt, last_error, now() - created_at AS age, available_at, lease_until,
         CASE WHEN lease_until > now() THEN 'leased'
              WHEN available_at > now() THEN 'delayed' ELSE 'ready' END AS state
  FROM alert_event_jobs WHERE finished_at IS NULL
)
SELECT *, count(*) FILTER (WHERE state = 'ready') OVER () AS ready_count,
       count(*) FILTER (WHERE state = 'delayed') OVER () AS delayed_count,
       max(age) OVER () AS oldest
FROM queue ORDER BY age DESC, eventid LIMIT 100;

SELECT outcome, count(*) FROM alert_event_jobs
WHERE finished_at IS NOT NULL GROUP BY outcome;
SELECT count(*) AS delivery_pending FROM alerts WHERE status = 0;
```

- `plan` означает чтение правил, `enqueue` — запись оставшихся операций.
  `attempt` меняется при выдаче, `lease_until` ограничивает владение одной
  минутой. Поколение попытки защищает от позднего результата прежнего worker.
- `ready` доступно сейчас, `leased` в работе, `delayed` ожидает `available_at`.
  Повтор откладывается на 1, 2, 4 и далее до 256 секунд плюс менее секунды
  случайного разброса. Ограничения в пять попыток для постановки нет.
- При росте возраста проверьте доступность БД и роли worker. В журнале
  `cannot claim event notification` указывает на сбой выдачи,
  `retry event notification` содержит этап, попытку, возраст и задержку.
  При `scheduled=false` проверьте итог в БД и срок аренды. Ошибки `host`, `tags`,
  `correlation`, `timeperiod` требуют проверки соответствующих данных и прав.
  При `host` проверьте версию схемы, права чтения `functions`, `items`, `hosts`,
  чтения и вставки `problem_hosts`, а также соответствие ненулевого
  `items.hostid` записи в `hosts`. Сверьте `eventid`, `recovery_of`, `attempt`,
  `reason`, `delay` и `scheduled` в журнале. После устранения причины дождитесь
  автоматического повтора. Отсутствие привязки или пустое имя допускается
  без повтора. Проверьте техническое имя и регистрацию функций триггера,
  если действие пропущено из-за данных. Снимок текущей проблемы сохраняется.
  В `invalid_suppression:17` и `invalid_correlation:23` число указывает на
  `suppressionid` или `correlationid`. Проверьте указанное правило.
  Для `invalid_condition:42` проверьте тип, оператор и значение условий
  действия с `actionid=42` в `action_conditions`. Если хотя бы одно корректное
  условие не совпало, сервер пропускает это действие независимо от порядка
  условий. Если из-за ошибки нельзя определить применимость действия,
  сервер повторяет планирование события после задержки.
  При `planning_timeout` или `enqueue_timeout` проверьте задержки и блокировки БД.
  После 40 секунд работы сервер отводит до 3 секунд на запись повтора,
  пока активен родительский контекст и действует аренда.
  При `enqueue` сверьте
  ссылки плана и существующие ключи, не сбрасывайте отправленные записи.
- `maintenance`, `suppressed`, `linked`, `correlated`, `no_actions`,
  `no_operations`, `trigger_removed` и `closed` — конечные решения. `queued` подтверждает
  завершение постановки. Отдельный счётчик `delivery_pending` показывает
  уже созданные уведомления, ожидающие доставки или шага эскалации.

Открытия и восстановления используют общую очередь на ролях `worker`
и `all`. Роль `api` её не обрабатывает. Для разбора конкретного открытия
задайте в psql его идентификатор. Число попыток и количество уведомлений
вычисляются отдельно. Для базы в UTF-8 проверка пустого имени использует
тот же набор пробельных символов, что и Go `strings.TrimSpace`, независимо от локали БД.

```sql
\set opening_id 101
SELECT p.eventid, h.hostid, h.host_name,
       CASE WHEN h.eventid IS NULL THEN 'no_snapshot'
            WHEN h.hostid IS NULL THEN 'unbound'
            WHEN btrim(h.host_name,
                       U&'\0009\000A\000B\000C\000D\0020\0085\00A0\1680'
                    || U&'\2000\2001\2002\2003\2004\2005\2006\2007\2008\2009\200A'
                    || U&'\2028\2029\202F\205F\3000') = '' THEN 'empty_name'
            ELSE 'known' END AS host_state
FROM problem p LEFT JOIN problem_hosts h USING (eventid)
WHERE p.eventid=:'opening_id'::bigint;

SELECT p.eventid AS opening_id, p.r_eventid AS recovery_id, r.value,
       j.attempt, j.planned, j.outcome, j.last_error,
       j.available_at, j.lease_until, j.finished_at,
       (SELECT count(*) FROM alerts a WHERE a.eventid=p.eventid
         AND a.status=0 AND a.dedupe_key NOT LIKE 'recovery:%') AS old_pending,
       (SELECT count(*) FROM alert_event_operations x
         WHERE x.eventid=p.r_eventid) AS remaining_ops,
       (SELECT count(*) FROM alerts a WHERE a.eventid=p.r_eventid) AS notifications
FROM problem p LEFT JOIN events r ON r.eventid=p.r_eventid
LEFT JOIN alert_event_jobs j ON j.eventid=p.r_eventid AND j.recovery_of=p.eventid
WHERE p.eventid=:'opening_id'::bigint;

SELECT a.alertid, a.eventid, a.actionid, a.status, a.retries,
       a.next_attempt_at, a.delivery_lease_until,
       (SELECT count(*) FROM alert_deliveries h WHERE h.alertid=a.alertid) AS attempts
FROM alerts a JOIN problem p ON p.r_eventid=a.eventid
WHERE p.eventid=:'opening_id'::bigint ORDER BY a.alertid;
```

При `planning_missing` проверьте связь событий и строку проблемы.
При `enqueue_foreign_key` восстановите отсутствующую запись действия,
пользователя или канала из проверенной копии с прежним ID. Удаление
действия после постановки может каскадно удалить уведомления.
При `enqueue_conflict` сравните операцию и существующее уведомление.
Суффикс `transaction_retry` означает конфликт транзакций. После устранения
причины дождитесь `available_at` или истечения аренды. Не меняйте статусы,
поколения и версии миграций вручную. После 30 дней отсутствие завершённого
задания само по себе не доказывает потерю сообщения.

После восстановления повторите запросы. Проверьте уменьшение отставания,
появление итогов и записи `alerts` и `alert_deliveries` для интересующего события.
Для обновления и отката см. [схему БД](docs_database.md).

#### Очередь доставки

Этот запрос показывает уже созданные уведомления. Возраст считается
от создания записи, включая ожидание запланированного шага.

```sql
WITH queue AS (
  SELECT created_at, CASE
    WHEN delivery_lease_until > now() THEN 'busy'
    WHEN delivery_lease_until IS NOT NULL THEN 'expired'
    WHEN next_attempt_at > extract(epoch FROM now()) THEN 'delayed'
    ELSE 'ready' END AS state
  FROM alerts WHERE status = 0
)
SELECT state, count(*), now() - min(created_at) AS oldest
FROM queue GROUP BY state ORDER BY state;
```

При росте `ready` проверьте доступность PostgreSQL, роль `worker` или `all`
и задержки канала. Для `delayed` сверьте расписание и `last_error`.
У `busy` срок аренды сдвигается примерно каждые 20 секунд. После остановки
обработчика и восстановления связи с БД оставьте просроченные строки
для автоматической выдачи. Не меняйте вручную статус и поколение.

```sql
SELECT a.alertid, a.eventid, a.status, a.retries, a.active_step_id, a.delivery_generation,
       a.delivery_lease_until, to_timestamp(a.next_attempt_at) AS due,
       d.deliveryid, d.status AS result, d.escalation_step
FROM alerts a LEFT JOIN alert_deliveries d
  ON d.alertid=a.alertid AND d.delivery_generation=a.delivery_generation
WHERE a.alertid=42;
```

В журнале `alert delivery` смотрите поля `stage`, `class`, `attempt`, `step`.
`claim` и `renew` указывают на выдачу и продление. При `lease_lost` запись
мог забрать другой процесс. `closed` означает отмену. При `cycle_start`, `confirm` или
`finish` проверьте доступность записи в БД. При `commit_unknown` сервер
проверяет историю по поколению и может повторить фиксацию с тем же правом.
Если недоступна и сверка (`reconcile`), проверьте состояние после
восстановления. Отсутствие истории возможно при отсрочке до отправки
и при потере подтверждения после внешнего приёма. Сверьте операцию
с получателем перед ручным вмешательством.

Подробно — [docs_triggers_events.md](docs_triggers_events.md).

### 2.6 Discoverer (обнаружение)

Сетевое обнаружение (TCP-проверки по диапазонам IP) и авторегистрация активных агентов
по `host_metadata`. Подробно — [docs_discovery.md](docs_discovery.md).

### 2.6a Templates (шаблоны) и LLD

- **Шаблоны** — при привязке шаблона к хосту (`POST /hosts/{id}/templates`) его
  элементы **материализуются** на хост (помечаются `params._template_id`); при
  отвязке (`DELETE /hosts/{id}/templates/{templateid}`) — удаляются.
- **LLD** — движок `internal/lld`: discovery-элемент (JSON) → макросы `{#MACRO}` →
  фильтры/overrides → материализация items/triggers → grace period. Прототип элемента
  имеет `type` (active/passive); после запуска кэш перезагружается, чтобы новые
  элементы стали видны trapper'у.
- Discovery-ключ агента: `vfs.fs.discovery` (JSON-массив `{#FSNAME}`/`{#FSTYPE}`).

### 2.7 Housekeeper (очистка)

Удаляет устаревшие события, записи аудита и закрытые проблемы; применяет per-item/group
retention-политики (`retention_policies`/`retention_bindings`, приоритет item > group >
global). Глобальный retention истории/трендов задаётся политиками TimescaleDB.

### 2.8 Alerter (алертинг)

При наличии основной БД роли `worker`, `all` и роль по умолчанию запускают
обработчики постановки и доставки. Роль `api` задания не забирает.
Пустую очередь постановки сервер проверяет через секунду. Цикл доставки
просыпается каждые 5 секунд. За проход он берёт по одному уведомлению,
до 100 подряд. Срок владения составляет 60 секунд, продление выполняется
раз в 20 секунд. Вся обработка одной выдачи ограничена 5 минутами.

При остановке сервер прекращает выдачу, отменяет ввод и вывод и ждёт
обработчики в общем бюджете 20 секунд. На фиксацию известного итога
отведено до 3 секунд, при потере ответа ещё до 3 секунд на сверку
и запись. После аварийной остановки другой процесс сможет продолжить
работу после истечения аренды.

При постановке и доставке используются следующие настройки и данные.

- условия действий: severity, имя проблемы, имя хоста;
- каналы доставки: webhook, SMTP, script (script выключен по умолчанию);
- фоновый цикл доставки с экспоненциальным повтором и логом `alert_deliveries`;
- подавление уведомлений на время active maintenance и по suppression-правилам;
- макросы `{TRIGGER.NAME}` и `{EVENT.ID}`.

Подробно — [docs_triggers_events.md](docs_triggers_events.md).

---

## 3. Поток обработки значения

```mermaid
flowchart TD
    A[Сбор: poller / trapper] --> B[Предобработка: jsonpath/xml/delta/js/prometheus/throttling/validation/fallback]
    B --> C[Запись в history*: TimescaleDB]
    C --> D[Агрегация в trends*: по часам]
    C --> E[Триггеры: события / проблемы]
    E --> F[Публикация: WebSocket / NATS]
    E --> G[Задание в PostgreSQL] --> H[План операций] --> I[Уведомления] --> J[Доставка]
```

---

## 4. Кэширование конфигурации

`omny-server` кэширует хосты и элементы в памяти. Кэш перечитывается после изменений
через API и после авторегистрации хоста.

---

## 5. Внутренние элементы (self-monitoring)

| Ключ | Описание |
|------|----------|
| `omny[values,processed]` | Количество обработанных значений |
| `omny[polls,failed]` | Количество неудачных опросов |
| `omny[queue]` | Размер очереди (резерв) |

Также доступен endpoint `/metrics` (Prometheus): пул БД (`omny_db_pool_*`), латентность
запросов (`omny_db_query_*`), гипертаблицы (`omny_hypertable_size_bytes/chunks/compressed_chunks`),
применение retention (`omny_retention_items_deleted` с label `policy`, `omny_retention_errors`).

---

## 6. API и безопасность

- **REST API** (`/api/v1`) — CRUD хостов/элементов/триггеров/шаблонов, история/тренды,
  проблемы/события, дашборды, сервисы, пользователи, аудит.
- **gRPC API** — `ProxyService` (`GetConfig`, `SendData`).
- **JWT-аутентификация** + RBAC, аудит изменений.
- **Rate limit** — token bucket per-user/IP (429 при превышении) + лимит тела запроса (1 MiB).

Подробно — [docs_api.md](docs_api.md).

### 6.1 RBAC-роли

| Роль | Права |
|------|-------|
| `admin` | полный доступ (суперпользователь) |
| `security_admin` | управление TLS/PSK/cert, secret references |
| `config_admin` | hosts/items/templates/actions (запись конфигурации) |
| `operator` | просмотр, acknowledge, maintenance |
| `read_only` | только чтение |
| `user`/`guest` | базовые роли (совместимость) |

### 6.2 TLS/PSK/mTLS

| Соединение | Порт | Режим |
|------------|------|-------|
| Agent passive (server → agent) | 10050 | TLS connect (omny_psk/cert) |
| Agent active (agent → server) | 10051 | TLS accept (omny_psk/cert) |
| Proxy ↔ server | gRPC 9090 | mTLS |
| Gateway ↔ server | gRPC 9091 | mTLS |
| REST API | 8080 | TLS (reverse proxy или встроенный) |

- PSK-секрет задаётся ссылкой (`psk_file`/`psk_env`), не plaintext.
- `profile: production` отклоняет `unencrypted`-режим.

---

## 7. Конфигурация

```yaml
listen: ":8080"          # REST API
grpc_listen: ":9090"     # gRPC (proxy/gateway)
trapper_listen: ":10051" # активные агенты
db:
  dsn: "postgres://omny:secret@postgres:5432/omny?sslmode=disable"
nats:
  url: "nats://nats1:4222,nats://nats2:4222,nats://nats3:4222"  # NATS cluster
  stream: "omny"
jwt_secret: "change-me"
workers:
  pollers: 10
logging:
  level: "info"
  format: "json"
profile: "production"

# Масштабирование/HA
role: "all"                 # api | worker | all
deployment_profile: "standard"  # single | standard | large
worker_id: 0                # 0-based shard index
worker_count: 3             # total worker shards

tls:                        # mTLS для gRPC (proxy/gateway)
  mode: cert
  cert_file: "/etc/omny/server.crt"
  key_file: "/etc/omny/server.key"
  ca_file: "/etc/omny/ca.crt"

agent_tls:                  # TLS/PSK для агентов
  accept:
    mode: omny_psk
    psk_identity: "omny-server"
    psk_file: "/run/secrets/omny-psk"
  connect:
    mode: omny_psk
    psk_identity: "omny-server"
    psk_file: "/run/secrets/omny-psk"

rate_limit:
  requests_per_minute: 600
  body_limit_bytes: 1048576
```

---

## 8. Отказоустойчивость

- **Stateless** — состояние в БД, можно запускать несколько реплик.
- **At-least-once** — события публикуются в NATS JetStream.
- **Graceful shutdown** — корректное завершение воркеров без потери данных.
- **Идемпотентность** — alerter `FOR UPDATE SKIP LOCKED` + `dedupe_key` unique,
  тренды `ON CONFLICT`, housekeeper/aggregator advisory locks.

### 8.1 Роли (api | worker | all)

- `api` — только REST/gRPC/WebSocket (stateless API-слой);
- `worker` — только фоновые задачи (scheduler/trapper/alerter/trends/housekeeper/discovery);
- `all` — и то, и другое (по умолчанию).

### 8.2 Worker sharding + leases (динамический rebalancing)

- Шардирование опроса по `hash(host_id) % N == position`, где `N` — число
  **активных** worker'ов, а `position` — индекс worker'а в отсортированном списке
  активных лизингов (duplicate polls = 0).
- Таблица `worker_leases` с fencing tokens: worker захватывает лизинг и продлевает
  его; при потере лизинга прекращает опрос.
- **Failover rebalancing**: при падении worker'а его лизинг истекает, он исключается
  из активного списка, и его хосты перераспределяются между оставшимися worker'ами.
- `deployment_profile` задаёт ожидаемое число шардов: `single`=1, `standard`=3, `large`=8.

### 8.3 Синхронизация кэша и fan-out через NATS

- **Config sync**: при изменении конфигурации через API публикуется `config.reload`
  (core NATS broadcast), worker'ы перезагружают in-memory кэш.
- **Event fan-out**: worker публикует realtime-события (`problems`/`events`) в NATS,
  api-реплики пересылают их своим WebSocket-клиентам.
- `nats.url` принимает список адресов через запятую — клиент автоматически
  переподключается к доступному узлу кластера.

---

## 9. Что ещё не реализовано

SNMP/HTTP/SSH/Telnet/IPMI/JMX и calculated/aggregate элементы,
корреляция событий/планировщик эскалаций (базовая часть алертинга
реализована).
