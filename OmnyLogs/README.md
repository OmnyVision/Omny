# OmnyLogs — приём и чтение файловых журналов

OmnyLogs обслуживает GET /api/v1/logs из отдельной PostgreSQL. Эндпоинт принимает Bearer-токен OmnyServer. Нужен положительный hostid. Допустимы source, включительные границы from/till (Unix seconds), limit до 20 и offset. Ответ содержит result и total. Сортировка — clock DESC, logid DESC. Для локального каталога учитываются только строки активного hostid. Режим приёма ниже дополнительно подключает авторитетный каталог OmnyServer. Агенты направляют файловые журналы на TCP-порт 10051, прокси — на gRPC-порт 9090. Настройки адресов и сертификатов приведены в [инструкции развёртывания](../OmnyDocs/settings/11_OmnyLogs.md).

## Запуск локального стенда

Используйте новый локальный Compose-проект с пустыми томами. Для БД OmnyServer этот стенд закрепляет образ TimescaleDB по digest: штатная версия 2.16.1 отклоняет создание уникального индекса в существующей миграции 00023 на сжатой гипертаблице. Для БД OmnyLogs используется PostgreSQL 16.

Из OmnyDeploy задайте POSTGRES_PASSWORD и JWT_SECRET для существующего сервера, а также независимые LOGS_ADMIN_PASSWORD, LOGS_MIGRATOR_PASSWORD и LOGS_READER_PASSWORD для отдельной БД. Первый запуск создаёт БД omny_logs и роли. Мигратор последовательно применяет версии 1–5 в транзакции. При повторном запуске он сверяет версию. Пользователь logs_reader читает vm_logs, log_hosts и logs_schema_version.

```sh
docker compose -p omny-logs-local -f docker-compose.yml -f docker-compose.logs.yml up -d --build omny-server omny-logs omny-frontend
```

По умолчанию nginx доступен на localhost:808, OmnyLogs — на 127.0.0.1:8083. Пустая БД даёт пустую выборку. Для разработки Vite с этим стендом выполнить в OmnyFrontend:

```sh
OMNY_LOGS_ORIGIN=http://127.0.0.1:8083 npm run dev
```

OMNY_SERVER_ORIGIN по умолчанию http://localhost:8080. Docker-образ nginx принимает OMNY_SERVER_ADDRESS и OMNY_LOGS_ADDRESS в формате host:port. Без отдельного адреса OmnyLogs frontend возвращает HTTP 503 для журналов. Укажите адрес, перезапустите Vite или пересоздайте контейнер nginx и повторите запрос. Для переноса из старого хранилища используйте [промежуточную версию с адаптером](../OmnyDeploy/backup/logs-cutover.md).

## Процесс и конфигурация

| Переменная | Назначение |
|---|---|
| LOGS_DSN | Строка подключения pgx к omny_logs. Пароль можно передать стандартной переменной PGPASSWORD. |
| JWT_SECRET | Секрет проверки токенов OmnyServer. Требуется при запуске HTTP. |
| LOGS_LISTEN | Адрес HTTP, по умолчанию :8080. |
| LOGS_MAX_CONNS | Максимальный размер пула, по умолчанию 10. |
| LOGS_QUERY_TIMEOUT | Время на чтение страницы, по умолчанию 5s. |

Команда omny-logs migrate использует роль мигратора. Команда omny-logs запускает HTTP с правами читателя. GET /healthz проверяет работу процесса, GET /readyz проверяет доступность БД и поддерживаемую версию схемы.

## Воспроизведение приёмки

Нужны Docker Compose, Python 3, Node 22 с установленными зависимостями OmnyFrontend и локальный Chromium или Google Chrome (путь можно задать CHROME_BIN). Из корня checkout:

```sh
docker build -t omny-server:logs-stage1 -f OmnyServer/Dockerfile .
docker build -t omny-logs:stage1 -f OmnyLogs/Dockerfile .
docker build -t omny-frontend:logs-stage1 OmnyFrontend
(cd OmnyFrontend && npm ci)
python3 OmnyDeploy/verify/logs_stage1.py
```

Тест создаёт изолированный Compose-проект со случайными портами, секретами и новыми томами. Он создаёт пользователя и хосты через OmnyServer, сравнивает ответы старого и нового API, проверяет повторную миграцию и согласованность страницы при конкурентной вставке. Затем браузер работает через nginx и через Vite. После сценария отказа тест удаляет созданный им стенд.

## Этап 2. Приём в двухбазовой установке

OmnyLogs принимает JSON `log data` в line/ZBXD по TLS и целую партию ProxyData методом LogsService.WriteProxy по gRPC/mTLS. Лимиты на партию — 1 МиБ и 1000 записей. Метод Forward делегирует исходную идентичность только при совпадении сертификата адаптера с LOGS_ADAPTER_FINGERPRINT. Методы определены в [logs.proto](../OmnyProto/logs.proto).

OmnyServer авторизует исходный сертификат, проверяет имя и назначение прокси по сохранённому config_id, затем закрепляет вид sample_id в sample_owners. OmnyLogs пишет log_receipts и vm_logs в одной локальной транзакции с synchronous_commit=on. После тайм-аута повтор отправляется с исходным sample_id. Идентичная разрешённая запись даёт stored, конфликт данных или типа — rejected. Потеря связи с каталогом или хранилищем оставляет запись для retry. Прямой пакет без ID имеет прежний суммарный ответ.

Каталог хостов восстанавливается от ревизии 0 и догоняется страницами по 256 изменений. Изменения каталога и курсор применяются атомарно. Удалённый hostid сразу исключается из выдачи через Lookup, а локальная отметка защищает от поздней записи. Очистка при старте и раз в час удаляет payload порциями по 1000 строк, одна реплика за проход. По умолчанию срок — 3 дня по исходному clock. Квитанции остаются в БД.

### Конфигурация

К двум файлам Compose этапа 1 добавить [docker-compose.logs-ingest.yml](../OmnyDeploy/docker-compose.logs-ingest.yml). Overlay предоставляет привязанные к localhost TCP 11051 и gRPC 19090, запускает выдачу ограниченных прав роли logs_writer после миграций и сохраняет отдельный read-only пул HTTP. Для действующего проекта предварительно планировать применение миграции OmnyServer 00032: во время переноса существующих ID и начального списка хостов она блокирует новые записи в ingest_receipts и изменения hosts. На стенде применялась к локальной БД.

| Настройка | Значение |
|---|---|
| LOGS_SERVER_CONFIG | Путь к конфигу OmnyServer. В секции tls поставить mode: cert, пути к ca.crt, tls.crt, tls.key под /etc/omny/tls. Указать logs_control_fingerprint (SHA-256 DER сертификата OmnyLogs, lowercase hex), ingest_sources с разрешёнными именами и proxy_bindings с ID и именами прокси. |
| LOGS_SERVER_TLS_DIR, LOGS_TLS_DIR | Раздельные каталоги с ca.crt, tls.crt, tls.key каждой стороны. DNS SAN соответствует имени сервиса внутри сети; сертификаты для взаимного TLS имеют необходимые назначения serverAuth/clientAuth. Ключ OmnyLogs должен читаться UID 65534. |
| LOGS_CONTROL_ADDR | В overlay omny-server:9090. В режиме чтения этапа 1 переменная отсутствует. |
| LOGS_WRITER_PASSWORD, LOGS_WRITER_DSN | Пароль отдельной роли записи и строка подключения к omny_logs. DSN с пользователем logs_writer задаёт overlay. |
| LOGS_ADAPTER_FINGERPRINT | Отпечаток сертификата OmnyServer для Forward. При пустом значении метод отключён. |
| LOGS_RETENTION_DAYS | Положительное число суток хранения payload. |
| LOGS_TCP_LISTEN, LOGS_GRPC_LISTEN | Адреса приёма внутри контейнера, по умолчанию :10051 и :9090. |

`GET /metrics` выдаёт JSON со счётчиками stored, duplicate, retry, rejected, ошибок control API и БД, суммарным временем commit и выдачи в микросекундах, отставанием каталога и отметкой последней успешной очистки. При двух репликах показатели читаются отдельно с каждой. `/readyz` проверяет схему и доступность авторитетного каталога. Текст сообщений в метки не попадает.

### Воспроизведение приёмки

Из корня checkout, используя те же предпосылки, что для этапа 1, а также Go и OpenSSL:

```sh
docker build -t omny-server:logs-stage2 -f OmnyServer/Dockerfile .
docker build -t omny-logs:stage2 -f OmnyLogs/Dockerfile .
docker build -t omny-frontend:logs-stage1 OmnyFrontend
python3 OmnyDeploy/verify/logs_stage2.py
```

Сценарий самостоятельно выпускает временный CA и отдельные сертификаты агента, прокси и сервисов, назначает хост, поднимает две реплики и две базы, отправляет строки по обоим транспортам и открывает вкладку в браузере. Временный Compose-проект удаляется после прогона. Для повторной проверки изолированного режима чтения на тех же образах использовать `STAND_SERVER_IMAGE=omny-server:logs-stage2 STAND_LOGS_IMAGE=omny-logs:stage2 python3 OmnyDeploy/verify/logs_stage1.py`.

После подготовки сертификатов, переменных и файла LOGS_SERVER_CONFIG отдельный локальный стенд можно запустить из OmnyDeploy:

```sh
docker compose -p omny-logs-local -f docker-compose.yml -f docker-compose.logs.yml -f docker-compose.logs-ingest.yml up -d --build omny-server omny-logs omny-frontend
```

## Архивная процедура для промежуточного OmnyServer (до схемы 00035)

Команды и режимы в этом разделе относятся к образам этапов 3–4. Для репетиции переноса с адаптером используйте исходники этапа 4 на ревизии `343ae48`.

Все реплики OmnyServer читают строку `logs_route` из основной БД. Миграция 00033 создаёт её в режиме `local`. Клиенты продолжают использовать прежний адрес. Для стенда добавьте [overlay адаптера](../OmnyDeploy/docker-compose.logs-adapter.yml) после трёх файлов Compose этапа 2. Он задаёт внутренние адреса `LOGS_FORWARD_RPC=omny-logs:9090` и `LOGS_FORWARD_HTTP=omny-logs:8080`. Для RPC сервер предъявляет свой клиентский сертификат из секции `tls` и проверяет DNS-имя OmnyLogs. Прямым агентам с сертификатами настройте `agent_tls.accept` на OmnyServer. Для проверки исходного удостоверения используются прежние `ingest_sources` и `proxy_bindings`.

| Режим | TCP log data и логовая часть SendData | GET /api/v1/logs на порту OmnyServer |
|---|---|---|
| local | Прежний Writer и квитанции основной БД | Основная БД |
| paused | Для ожидающих доставки ID возвращается retry, legacy-пакет получает failed | Основная БД |
| forward | OmnyServer вызывает LogsService.Forward по mTLS. При недоступности приёмника запись остаётся в очереди клиента | Внутренний HTTP OmnyLogs с исходными Bearer и параметрами запроса. При недоступности возвращается 503 |

На тестовом стенде режим можно проверить и переключить в psql основной БД. Каждое изменение ниже выполняется отдельной транзакцией. UPDATE дожидается локальных транзакций записи, а при выходе из forward — активных вызовов адаптера. Режим применяется и к соединениям, открытым до его изменения. Прямые входы OmnyLogs управляются отдельно.

```sql
SELECT mode, retention_enabled FROM logs_route WHERE singleton;
UPDATE logs_route SET mode='paused' WHERE singleton;
UPDATE logs_route SET mode='forward' WHERE singleton AND mode='paused';
```

Для отдельной остановки очистки старой таблицы в режиме local установите `retention_enabled=false` в той же строке. В paused и forward совместимый housekeeper пропускает удаление строк vm_logs. Барьер на вставку в старую таблицу действует в самой БД. Перед миграцией обновите все экземпляры housekeeper. Промышленное переключение с данными, очередями и сверкой квитанций описано в этапе 4.

Сервер проверяет все кадры SendData и повторяющиеся ID до разделения партии. Метрики получает прежний Writer, логи группируются по хосту и версии назначения. Для каждой группы сервер проверяет batch_id, набор ID, статусы и счётчики ответа OmnyLogs. Ошибка транспорта или несогласованный ответ даёт retry для группы. Клиент получает один исходный batch_id и подтверждение на каждый уникальный ID. Старый запрос без ID имеет суммарный ответ. Гарантия дедупликации при потере ACK требует устойчивого sample_id у отправителя.

### Приёмка адаптера

Для прогона нужны Docker Compose, образы этапа 2, Go с CGO, компилятор C, Python 3 и OpenSSL. Команды выполняются из корня checkout.

```sh
docker build -t omny-server:logs-stage3 -f OmnyServer/Dockerfile .
docker build -t omny-logs:stage3 -f OmnyLogs/Dockerfile .
python3 OmnyDeploy/verify/logs_stage3.py
```

Сценарий собирает текущие бинарники OmnyAgent и OmnyProxy без изменений клиента. Он использует временные сертификаты, порты, каталоги очередей и два отдельных тома PostgreSQL. Чтобы потерять финальный ACK, тест блокирует вставку в БД логов и приостанавливает процесс отправителя. После фиксации записи тест завершает отправитель и запускает его с той же очередью. Число строк и квитанции проверяются отдельно от состояния клиента.

## Этап 4. Перенос и возврат данных

В образ входит /omny-logs-transfer. Команда inventory оценивает обе категории данных источника, строки журналов и квитанции подтверждений. Команды copy и verify работают с одним экспортированным PostgreSQL-снимком. Утилита ведёт в целевой БД журнал диапазонов и SHA-256, переносит исходные идентификаторы, время, адреса, хеши, ревизии хостов и состояние sequence. При возобновлении завершённые страницы того же запуска пропускаются, полная сверка перечитывает обе БД. Команды rollback-verify и rollback-apply восстанавливают логовую часть основной БД через временные таблицы.

Рабочие службы используют собственные подключения. Переменные LOGS_TRANSFER_SOURCE и LOGS_TRANSFER_DESTINATION предназначены для отдельного процесса переноса. Порядок выдачи доступа, команды, режимы записи и очистки, сборка образов, комплектация Helm Secret и восстановление пары резервных копий описаны в [инструкции этапа 4](../OmnyDeploy/backup/logs-cutover.md).

Для автономной проверки из корня рабочего дерева соберите образы `omny-server:logs-stage4` и `omny-logs:stage4` с Dockerfile соответствующего сервиса из ревизии `343ae48`. Стенд также использует образ frontend этапа 1, Go, локальный Chrome и OpenSSL. Запустите `make -C OmnyDeploy verify-logs-transfer`. Сценарий создаёт временные базы, каталог и архивы, сверяет счётчики и API, повторяет доставку и восстанавливает обе БД в новый проект.


## Проверка прямой доставки

Соберите текущий OmnyServer с тегом `omny-server:logs-stage5` и OmnyLogs с тегом `omny-logs:stage4` либо передайте свои образы в `STAND_SERVER_IMAGE` и `STAND_LOGS_IMAGE`. Для проверки страниц нужен образ OmnyFrontend с тегом `omny-frontend:logs-stage1` либо переменная `STAND_FRONTEND_IMAGE`. Для `make -C OmnyDeploy verify-logs-direct` нужны Docker Compose, Go с CGO, OpenSSL, Python 3 и утилита `snmptrap` из Net-SNMP. Проверка поднимает две отдельные БД, воспроизводит повторную доставку агента и прокси после потери подтверждения и проверяет работу остальных сервисов при остановленном OmnyLogs.

## Снимок прав источников (IS-33)

В режиме приёма Logs с интервалом 14–15 с (случайный сдвиг до секунды между репликами) запрашивает полный снимок на существующем mTLS-соединении. На попытку отведено 10 с. Загрузки одного процесса последовательны. Начальная Sync, запись, ClaimLogIDs и HTTP-проверка хоста по-прежнему требуют Server. При отсутствии нового RPC у Server метрика unsupported растёт. Снимок не открывает автономный режим.

Для #35 доступны Service.Local.LookupLocal(ctx, id) и Service.Local.ResolveLocal(ctx, source, snapshot.VerifiedIdentity(state)). Передавайте tls.ConnectionState проверенного исходного соединения. Одного отпечатка адаптера или строки из Forward недостаточно. Поля Decision включают Category, Reason, HostID, Deleted, Generation и Until. Known с Deleted=true запрещает новую запись. Denied означает доказанный source_mismatch. Unknown требует повторной проверки, в частности при assignment_unavailable и incarnation_unconfirmed. ID проверяется отдельно от JWT и квитанций. Старую очередь прокси разрешает точная историческая пара владельца и config_id при действующем binding. Для переиспользованного имени прямого агента нужна отдельная авторизация на конкретный новый hostid. Текущий онлайн Resolve такого доказательства не предоставляет.

Попытка готовится в памяти и теряется при аварии. После подтверждённого заголовка общий максимум high и barrier в logs_access исключают возврат к другому содержимому. Полный образ, его digest, revision и generation заменяются одним UPDATE с synchronous_commit=on после seal и EOF. Триггер переноса действует на оба UPDATE. Старые версии освобождает PostgreSQL MVCC. Запись образа создаёт нагрузку на WAL и TOAST. Проверяйте autovacuum и место на диске. Индексы по имени, ID, правилам, привязкам и назначениям находятся в неизменяемом объекте процесса. Одна SQL-проверка сверяет его с обеими версиями и с независимыми logs_sync и log_hosts. Обновление другой реплики с тем же содержимым не продлевает собственное доверие. Смена данных блокирует прежний объект до собственного успешного обновления. Пул logs_reader для этого не подходит.

Схема 5 сверяет источник через представление `logs_access_source`. Если история переносов пуста и `installed_run` не задан, первый проверенный заголовок закрепляет UUID установки. До запуска проверьте адрес и сертификат Server. Если история есть, необходим завершённый перенос и точное совпадение с UUID указанного запуска. При несовпадении остановите приём и сверьте обе БД и адрес Server по [инструкции восстановления](../OmnyDeploy/backup/README.md#is-33). Автоматической перепривязки нет.

При изменении `paused` или `installed_run` PostgreSQL увеличивает `transfer_epoch`. Даже если процесс пропустил паузу, прежний снимок становится недействительным. После возобновления каждой реплике требуется новая полная загрузка. При изменении содержимого или номера переноса `invalid_through` запоминает предыдущий максимум поколений. Объект процесса с поколением не выше этой границы остаётся недействительным даже при возврате прежнего хеша. Обрыв обычного обновления с тем же содержимым сохраняет только исходный остаток срока.

В /metrics смотрите ingest.snapshot. Поля lease.trusted, age_ms, remaining_ms, cursor и last_success (Unix seconds), счётчик failures и фиксированные причины не содержат идентификаторов источников. Перед первым успехом last_success отсутствует. Проверяйте и состояние реплик, и строку БД.

```sql
SELECT high, generation, invalid_through, epoch, revision, observed_transfer,
       transfer_epoch, paused, origin, expected_origin, content=barrier AS same_hash,
       to_timestamp(issued_ms/1000.0), to_timestamp(expires_ms/1000.0)
FROM logs_access LEFT JOIN logs_access_source ON true;
```

Срок отсчитывается от transaction_timestamp() БД Server. Верхняя граница 60 с, дополнительно действуют сроки цепочек TLS сервиса и источника. При now + 2 с >= Until доверия нет. Синхронизируйте все узлы и БД, допустимое относительное расхождение 2 с. При нормальной связи и первой удачной попытке отзыв после активации виден за интервал опроса плюс доставку (до 25 с). При обрыве, задержке активации на устаревшей реплике или ошибке действует только исходный предел до 60 с от последнего допустимого среза. Если старым процессам всё ещё разрешён выпуск до активации, окно от редактирования файла не ограничено. При расхождении локального и серверного времени Logs, скачке относительно монотонных часов или истечении срока объект сбрасывается до следующего подтверждения. Синхронный неверный ход всех часов нельзя установить из самих БД.

Порядок [обновления и восстановления](../OmnyDeploy/backup/README.md#is-33) обязателен. Проверка из корня требует локальные исторические образы omny-logs:stage4 и omny-server:logs-stage4, Go с CGO, OpenSSL, Python 3 и Docker Compose.

```sh
docker build -t omny-server:is33 -f OmnyServer/Dockerfile .
docker build -t omny-logs:is33 -f OmnyLogs/Dockerfile .
make -C OmnyDeploy verify-logs-snapshot
```
