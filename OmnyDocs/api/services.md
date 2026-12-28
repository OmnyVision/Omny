# Сетевые контракты сервисов Omny

Порты ниже относятся к контейнерам штатного Compose. Хостовые адреса определяются публикацией портов. HTTP-примеры для интеграции предполагают доступ с локального стенда. REST с JWT, протокол агента и внутренний gRPC используют разные способы подключения.

## Адреса и назначение

| Кто принимает | Интерфейс | Что передаёт клиент |
|---|---|---|
| OmnyServer, 8080/TCP | REST, WebSocket, диагностика | HTTP с JSON, upgrade WebSocket или GET без тела |
| OmnyServer, 10051/TCP | Trapper | Расписание, значения активного агента, данные sender |
| OmnyServer, 9090/TCP | gRPC ProxyService | Идентификация прокси, снимок конфигурации, поток измерений |
| OmnyLogs, 8080/TCP | HTTP | Запросы журнала с JWT через фронтенд |
| OmnyLogs, 9090/TCP | gRPC LogsService.WriteProxy | Партии файловых журналов от OmnyProxy по mTLS |
| OmnyLogs, 10051/TCP | TCP line или ZBXD | Файловые журналы прямых агентов по mTLS |
| OmnyAgent, 10050/TCP | Пассивный опрос | Ключ метрики или JSON-запрос |
| OmnyProxy, 10052/TCP в Compose | Trapper для подчинённых агентов | Те же четыре вида запросов с проверкой назначения прокси |
| OmnyGateway, 9091/TCP и 162/UDP | gRPC GatewayService и SNMP trap | Запрос на опрос устройства или стандартная SNMP-датаграмма |
| OmnyWebservice, 8081/TCP | Отчёты | HTTP GET с токеном пользователя |
| OmnyFrontend, 80/TCP | UI и reverse proxy | HTML/JS по `/`, REST по `/api/`, WebSocket по `/ws` |

OmnyPkg и OmnyProto поставляют библиотеки и определения сообщений. OmnyMigrate запускается как CLI. OmnyDeploy описывает запуск процессов. Для этих компонентов клиент использует API целевого сервиса. PostgreSQL и NATS используют собственные клиентские протоколы.

## Служебный HTTP

Метод GET, тело отсутствует. Эти адреса размещены в корне соответствующего listener. Таблица указывает точный порт каждого обработчика.

| Сервис | Порт | Пути |
|---|---:|---|
| Server | 8080 | `/healthz`, `/readyz`, `/metrics` |
| Logs | 8080 | `/healthz`, `/readyz`, `/metrics` |
| Agent | 10055 | `/healthz`, `/readyz`, `/status` (при заданном ServerActive) |
| Proxy | 10053 | `/healthz`, `/readyz`, `/status` |
| Gateway | 9092 | `/healthz`, `/readyz`, `/metrics` |
| Webservice | 8081 | `/healthz`, `/readyz` |

Liveness возвращает HTTP 200 и `{"status":"ok"}`. Readiness возвращает HTTP 200 и `{"status":"ready"}`. При сбое зависимости ответ — HTTP 503, например `{"status":"unavailable","checks":{"spool":"timeout"}}`. Готовность агента проверяет listener, прокси — доступность spool для записи, шлюза — gRPC и приёмник traps, Webservice — успешный GET /readyz ядра.

`GET /metrics` OmnyServer возвращает `text/plain; version=0.0.4` для Prometheus. Среди рядов — `omny_uptime_seconds`, `omny_values_processed`, `omny_ingest_duplicates_total`, `omny_ingest_retries_total`, `omny_ingest_rejected_total` и `omny_polls_failed`.

**Agent, GET /status.** HTTP 200, объект JSON без обёртки result. При ошибке чтения очереди — HTTP 503 с текстом `queue unavailable`.

```json
{"queue_limit_bytes":268435456,"metric_reserve_bytes":67108864,"log_limit_bytes":201326592,"pending_log_bytes":0,"pending_metric_bytes":0,"paused_log_sources":0,"log_pause_reason":"","over_queue_limit":false,"over_log_limit":false,"pending_bytes":0,"rejected_bytes":0,"rejected_overflow":0,"oldest_age_sec":0,"pending_logs":0,"last_success":1795840089,"lost_measurements":0,"first_loss":0,"source_errors":0,"skipped_ranges":0,"rejected_by_reason":{},"delivery":"ready","log_route":"conflict","log_route_reason":"address_mismatch"}
```

`delivery` отражает готовность метрик и принимает `waiting_for_schedule`, `waiting_for_sample_results` или `ready`. `pending_bytes` и `rejected_bytes` показывают размер очередей. `last_success` и `first_loss` — Unix-секунды. `rejected_by_reason` группирует сохранённые отказы по причине. `rejected_overflow` — накопительный счётчик отказов получателя, для которых не хватило квоты на сохранение диагностики. Счётчик сохраняется в SQLite после перезапуска.

`log_route` показывает, куда текущий планировщик может отправлять логи. До получения расписания он сообщает `waiting_for_schedule`, без ACK метрик — `waiting_for_sample_results`, без ACK логов — `unsupported`. Маршрут `direct` ведёт на OmnyLogs по mTLS, `proxy` — на OmnyProxy через `ServerActive`. При `conflict` поле `log_route_reason` содержит `missing_local_address` (локальный адрес пуст), `address_mismatch` (адреса различаются) или `direct_transport_unavailable` (нет подготовленного прямого клиента). Во всех остальных состояниях причина пуста.

`skipped_ranges` — целочисленная сумма событий пропуска за время жизни локальной БД, включая границы смены поколения с неизвестным объёмом потерь. Сумма хранится по группам причин в `skip_totals`. Таблица `skips` содержит только последние 1024 события, уже включённые в итог. При обнаруженной перезаписи `copytruncate_rewrite` диапазон `[offset, offset)` относится к прежнему поколению. По этому счётчику нельзя определить число утраченных байтов или строк. При видимом уменьшении открытого файла потеря ранее прочитанного фрагмента даёт одну отметку `incomplete_rotated_line` на подтверждённой границе старого поколения. Если незавершённой строки не было, счётчик не меняется.

`pending_metric_bytes` и `pending_log_bytes` в сумме дают `pending_bytes`. `queue_limit_bytes` задаёт общий предел, `metric_reserve_bytes` — резерв для метрик, `log_limit_bytes` — предельный объём логов. `over_queue_limit` и `over_log_limit` показывают **превышение** соответствующего предела, включая старую БД с выключенным сбором. `paused_log_sources` считает источники, ожидающие места после последней попытки чтения. `log_pause_reason` принимает `queue_quota` при нехватке общего места, `log_quota` при исчерпании доли логов или пустую строку при отсутствии паузы. Когда причины различаются, отображается `queue_quota`. Ожидание между повторами и само получение ACK не сбрасывают паузу. При следующей попытке чтения причина обновляется при новом отказе по квоте и снимается при возобновлении чтения, другой ошибке или остановке сборщика. Штатная пауза сохраняет позицию и не увеличивает `source_errors` и `skipped_ranges`. Readiness проверяет listener.

**Proxy, GET /status.** HTTP 200. `config_id` обозначает загруженный снимок. `queue` — число записей, `oldest_age_sec` — возраст старшей записи, `last_success` — время успешной доставки. Счётчики показывают пропуски опросов и ошибки сбора или отправки.

```json
{"queue":0,"spool_files":0,"spool_bytes":50,"unconfirmed_bytes":0,"service_bytes":50,"rejected":0,"oldest_age_sec":0,"config_id":"a578ca51d3f2b003","missed_polls":0,"send_failures":0,"last_success":1795840081,"poll_failures":0}
```

## OmnyWebservice — отчёт по хостам

```sh
curl -fS http://127.0.0.1:8081/reports/hosts \
  -H "Authorization: Bearer $TOKEN" -o hosts.pdf
```

Передайте один заголовок `Authorization: Bearer <JWT>`. Параметры и тело отсутствуют. Webservice передаёт Bearer на каждую страницу настроенного OmnyServer. Переходы по редиректам отключены. Для установки с открытым ядром настройка `report.allow_anonymous: true` разрешает запрос без заголовка.

| HTTP | Результат |
|---|---|
| 200 | Готовый `application/pdf`, вложение `hosts.pdf`. Пустая выборка содержит текст «Нет хостов» |
| 401 | Bearer отсутствует, имеет неверный формат или отклонён ядром. Ответ содержит `WWW-Authenticate: Bearer` |
| 403 | Ядро отказало пользователю в доступе |
| 502 | Ошибка связи с ядром, неожиданный статус, неверный JSON, повторная несогласованность выборки или превышение лимита выборки |
| 504 | Истёк общий срок получения данных и построения отчёта |
| 500 | Ошибка построения PDF, включая превышение лимита страниц PDF |

Ошибки возвращаются текстом до выдачи вложения. Заголовок `X-Request-ID` связывает ответ с записью в журнале.

Webservice запрашивает `GET /api/v1/hosts?limit=100&offset=0` и увеличивает смещение на число полученных хостов. Он проверяет total и строго возрастающие ID. При расхождении один раз начинает с нуля. Компенсирующие добавления и удаления между запросами могут сохранить total и порядок ID. Для гарантии снимка на один момент нужна поддержка снимков в API ядра.

По умолчанию один отчёт допускает 10 000 хостов, 200 HTTP-страниц, 32 МиБ входных данных, 2 000 страниц PDF и 30 секунд. Обе попытки обхода расходуют общий бюджет HTTP-страниц, байтов и времени. Одна страница JSON ограничена 10 МиБ. Настройки приведены в [README сервиса](../../OmnyWebservice/README.md).

PDF сохраняет кириллицу, переносит длинные имена и повторяет ID и статус при продолжении строки на следующей странице. Пробельные символы в имени отображаются как пробелы. Символы вне BMP, управляющие символы и отсутствующие в шрифте глифы заменяются на `?`.


## OmnyServer — WebSocket /ws

Подключитесь по `ws://<host>/ws` (либо wss на TLS-прокси). После HTTP 101 передавайте отдельные текстовые JSON-сообщения. При включённой авторизации первое сообщение в течение 10 секунд должно содержать действующий JWT. После регистрации соединения в hub сервер отправляет `{"type":"ready"}`. При отключённой проверке токена это сообщение приходит сразу после регистрации.

| Действие | Клиент → сервер | Результат |
|---|---|---|
| Авторизация | `{"type":"auth","token":"<JWT>"}` | Успех подтверждается сообщением `{"type":"ready"}`. При отказе сервер отправляет `{"type":"unauthorized","error":"unauthorized"}` и закрывает соединение с кодом 4401 |
| Подписка | `{"type":"subscribe","channel":"events"}` | Последующие события канала приходят в этом соединении |
| Подписка на проблемы | `{"type":"subscribe","channel":"problems"}` | Сервер отправляет открытие проблемы и восстановление |
| Отписка | `{"type":"unsubscribe","channel":"events"}` | Доставка по указанному каналу прекращается |

Команды subscribe и unsubscribe применяются без отдельного ACK. При переподключении дождитесь нового ready, затем повторите подписку. При поэтапном выпуске сначала обновите все API-реплики, затем frontend. Для открытия проблемы канал events передаёт, например, `{"channel":"events","event":{"eventid":17,"value":1,"name":"Load","severity":4}}`. При восстановлении событие содержит `objectid` триггера и `value:0`. Актуальное состояние можно получить из REST `/problems` и `/events`.

## OmnyAgent, OmnyServer и OmnyProxy — TCP

Для `line` отправьте одно сообщение с переводом строки. Для несжатого ZBXD используйте заголовок из 13 байт: ASCII `ZBXD`, флаг 0x01, размер тела uint32 little-endian и четыре нулевых байта. Затем идут ровно указанные байты. Ответ использует формат входящего сообщения. Предел тела на пассивном агенте — 64 КиБ, на серверном trapper — 1 МиБ, на прокси — 4 МиБ. Расписание ограничено 4 МиБ с оформлением на проводе.

| Запрос | Тело и адресация | Что возвращает приёмник |
|---|---|---|
| Пассивный ключ, Agent | `agent.ping\n` или JSON `{"request":"agent.ping"}` с переводом строки | Строка `1` или JSON `{"response":"1"}`. Ошибка ключа имеет префикс `ZBX_NOTSUPPORTED` |
| Пассивный ZBXD, Agent | `{"request":"passive checks","data":[{"key":"agent.ping","timeout":3}]}`, одна проверка | Объект с version, variant=2, массивом data и строковым value либо error |
| Расписание, Server / Proxy | `{"request":"active checks","host":"node-1","host_metadata":"linux"}` | response, возможности supports_sample_results и supports_log_results, прямое назначение logs_address для журналов хоста при его наличии, массив data с key и delay. В ZBXD также itemid. При пустом расписании data может отсутствовать |
| Активная точка | `{"request":"agent data","host":"node-1","batch_id":"b1","data":[{"key":"agent.ping","value":"1","clock":1795840000,"ns":0,"sample_id":"s1"}]}` | Итог партии и результаты по ID. В ZBXD допустима адресация по itemid из расписания для этого хоста |
| Sender | `{"request":"sender data","data":[{"host":"node-1","key":"test.sender","value":"42"}]}` | response и info с числом обработанных записей и отказов. Для маршрута через Proxy ключ должен входить в его назначение |
| Журнал ВМ | `{"request":"log data","host":"node-1","batch_id":"b2","data":[{"source":"syslog","severity":"INFO","message":"started","clock":1795840000,"ns":0,"sample_id":"s2"}]}` | При обоих ACK и непустом logs_address журналы принимает OmnyLogs по согласованному адресу. При обоих ACK и пустом адресе журналы принимает OmnyProxy для разрешённого хоста. Для этого маршрута нужны batch_id и уникальные sample_id; максимум 256 строк в партии логов прокси |

Строка `stored` на прокси подтверждает запись в его локальную очередь. При проверке сквозной доставки найдите соответствующее значение в истории сервера. Для партии с ID сопоставляйте batch_id и результаты каждого sample_id; `retry` оставляет точку для повтора, `rejected` фиксирует окончательную причину. Используйте те же идентификаторы при повторе после потери ответа. До отправки проверяйте возможности, объявленные в расписании. Пример результата:

```json
{"response":"success","batch_id":"b1","info":"processed: 1; failed: 0; total: 1","results":[{"sample_id":"s1","status":"stored"}]}
```

Для внешнего Zabbix Agent 2 7.0.32 подтверждены пассивный опрос и sender. Его активный запрос расписания приходит с флагом 0x03 и отклоняется. [Побайтовые ограничения, режимы TLS и матрица совместимости](../docs_agent_protocol.md)

## gRPC — OmnyServer принимает ProxyService

Полное имя сервиса — `omny.proxy.v1.ProxyService`. Используйте сгенерированный protobuf-клиент. Ниже для удобства чтения показаны значения полей protobuf; при использовании protobuf JSON типы int64 и uint64 могут быть представлены десятичными строками. [Определения сообщений и номера полей](../../OmnyProto/proxy.proto)

**GetConfig** — унарный RPC. Передайте зарегистрированное `name`, `hostname`, версию прокси и `supports_logs`. Сервер сопоставляет имя и отпечаток удостоверения mTLS с `proxy_bindings`. При неизвестном удостоверении или несовпадении имени возвращается `PermissionDenied`, при недоступности снимков — `Unavailable`, при неподдерживаемом типе назначенного элемента — `FailedPrecondition`.

```json
{"name":"west","hostname":"collector-west","version":"0.1.0","supports_logs":true}
```

Успешный ответ содержит `config_id`, `supports_sample_results`, настроенный для этого прокси `logs_address` и список `hosts`. У хоста — `hostid`, `name`, `accepts_logs`, `items`. Элемент содержит `itemid`, `key`, тип сбора (0 или 7), `value_type`, `delay`, шаги `preprocessing` и параметры. `params` и `headers` в protobuf — **строки** с сериализованным JSON. Для пассивного элемента `params.agent_endpoint` внутри этой строки задаёт адрес агента. Сохраните config_id вместе с принятыми данными.

**SendData** — поток от клиента с одним финальным ответом сервера. После последнего фрагмента закройте сторону отправки (`CloseAndRecv` в Go). Во всех фрагментах одной партии передавайте одинаковый batch_id, фактический config_id, host и hostid. В `values` передаются itemid, key, value, clock, ns и sample_id; для log-элементов доступны source, severity, timestamp, logeventid, lastlogsize и mtime. Прокси отправляет файловые журналы отдельной партией в `LogsService.WriteProxy` на `logs_address`, с исходными hostid, config_id и sample_id. Для каждой части очереди он проверяет подтверждение соответствующего приёмника.

```json
{"hostid":12,"host":"node-1","config_id":"<снимок>","batch_id":"b1","values":[{"itemid":51,"key":"agent.ping","value":"1","clock":1795840000,"ns":0,"sample_id":"s1"}]}
```

Ответ `SendDataResponse` содержит success, info, processed, failed, total, batch_id и results. Значения перечисления SampleResult.Status — 0 unspecified, 1 stored, 2 retry, 3 rejected; поле reason поясняет исход. Сверяйте ID и полноту результатов до удаления точек из spool. Пределы на RPC — 1000 фрагментов, 1000 совокупных записей, 1 МиБ совокупного размера protobuf-сообщений. Превышение даёт `ResourceExhausted`, несовместимые ID партии — `InvalidArgument`, перегрузка — `Unavailable`.

## gRPC и UDP — OmnyGateway

Полное имя gRPC-сервиса — `omny.gateway.v1.GatewayService`. Оба RPC унарные. Успешный транспортный вызов возвращает объект с прикладным флагом `success`. При `false` читайте `error`, при `true` — строковое поле `value`. [Определения сообщений и типы](../../OmnyProto/gateway.proto)

| RPC | Вход | Пример результата |
|---|---|---|
| CollectJMX | `{"host":"jvm","port":8778,"object_name":"java.lang:type=Threading","attribute":"ThreadCount"}`. Дополнительно username и password. Шлюз выполняет HTTP GET к Jolokia по пути `/jolokia/read/<object_name>/<attribute>` | `{"success":true,"value":"37"}` |
| CollectSNMP | `{"host":"device","port":161,"version":"v2c","community":"public","oid":".1.3.6.1.2.1.1.3.0","mode":"get"}`. Для walk/bulk значения возвращаются через запятую. Порт 0 выбирает 161 | `{"success":true,"value":"317"}` |

Для SNMPv3 используются username, security_level (noAuthNoPriv, authNoPriv, authPriv), auth_protocol (MD5, SHA, SHA256), auth_password, priv_protocol (DES, AES) и priv_password соответственно уровню защиты. Ошибки удалённого агента, сети или чтения значения могут прийти в виде `{"success":false,"error":"..."}`.

SNMP trap передаётся стандартной UDP-датаграммой на порт 162 контейнера (10162/udp на хосте в Compose). Шлюз сопоставляет каждую переменную по IP отправителя и OID с настроенными host/key, записывает её в ограниченную очередь и доставляет через `sender data` с устойчивым ID. У отправителя UDP нет ответа. Приём проверяется по `/metrics` шлюза, доставку можно сверить через `GET /api/v1/history` по itemid. [Настройка правил, очереди и TLS](../../OmnyGateway/README.md)

При конфликте получателя непустой очереди или отсутствии подтверждения для старого остатка Gateway завершает запуск до открытия gRPC, UDP и HTTP. Готовность слушателей и счётчики процесса не показывают остаток на диске. [Проверка закрытой очереди и смена адреса](../settings/05_OmnyGateway.md#обслуживание-очереди-snmp).

Для `CollectJMX` задайте имя узла или IP, порт 1–65535, непустые ObjectName и атрибут. При HTTP 2xx и Jolokia status 200 шлюз возвращает исходный текст строки или компактный JSON для составного значения. Например, объект приходит как `{"success":true,"value":"{\"used\":12345}"}`. При отказе ожидайте `success=false` и код в `error`. Возможные причины: `invalid_request`, `transport_error`, `canceled`, `deadline_exceeded`, `http_status_<N>`, `application_status_<N>`, `invalid_json`, `missing_status`, `missing_value`, `null_value`, `response_too_large`. При отмене самого RPC клиент также может получить gRPC Canceled или DeadlineExceeded. Сырое тело ответа и Basic Auth в диагностику не входят.
