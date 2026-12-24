# Omny — База данных

Схема хранения конфигурации и метрик.

---

## 1. Выбор СУБД

**PostgreSQL** — для конфигурации (хосты, элементы, триггеры, шаблоны, пользователи).
**TimescaleDB** (расширение PostgreSQL) — для истории и трендов (гипертаблицы, retention).

---

## Журналы ВМ

После миграции OmnyLogs пишет в отдельную PostgreSQL `omny_logs`. Таблица `vm_logs` содержит текст и метаданные записей, `log_receipts` хранит квитанции для обработки повторных отправок, `log_hosts` — локальный каталог хостов. Срок хранения записей задаёт `LOGS_RETENTION_DAYS`. Квитанции сохраняются после очистки текста. В основной БД миграция 00035 удаляет старую `vm_logs` и квитанции `ingest_receipts.value_type = -1`. История элементов данных `history_log` и реестр `sample_owners` сохраняются.

## 2. Схема конфигурации (реализованные таблицы)

| Таблица | Назначение |
|---------|-----------|
| `hosts` | Хосты (имя, статус) |
| `hstgrp`, `hosts_groups` | Группы хостов и связи |
| `interface` | Сетевые интерфейсы хостов |
| `items` | Элементы данных (ключ, тип, интервал, единицы) |
| `applications`, `items_applications` | Приложения и связи |
| `templates`, `hosts_templates` | Шаблоны и привязка к хостам |
| `hostmacro` | Макросы хостов/шаблонов |
| `triggers` | Триггеры (выражение, приоритет) |
| `functions` | Связь триггер ↔ элемент |
| `events` | События |
| `problem` | Проблемы (жизненный цикл) |
| `template_links` | Наследование шаблонов (заготовка) |
| `autoreg_host` | Правила авторегистрации |
| `discovery_rule`, `dchecks`, `dhosts` | Сетевое обнаружение |
| `lld_rule`, `item_discovery` | LLD (заготовка, движок не реализован) |
| `dashboards`, `widget` | Дашборды и виджеты |
| `services`, `services_links`, `service_problem` | IT-сервисы |
| `users` | Пользователи (JWT + bcrypt) |
| `auditlog` | Аудит изменений |
| `item_state` | Последнее успешное значение элемента (`last_clock`) |
| `media_types` | Медиа-типы уведомлений (webhook/SMTP/script) |
| `actions` | Действия автоматического реагирования |
| `action_conditions` | Условия срабатывания действия |
| `action_operations` | Операции действия (отправка уведомления) |
| `user_media` | Привязка пользователя к медиа-типу (адрес доставки) |
| `alert_event_jobs` | Задания открытия по eventid, аренда, попытки и конечные решения |
| `alert_event_operations` | Оставшиеся операции плана по eventid и dedupe_key |
| `alerts` | Уведомления по событиям (статус, retries, dedupe/idempotency) |
| `escalation_recipient_progress` | Подтверждения получателей по уведомлению, шагу и отпечатку канала с адресом. Удаляются вместе с уведомлением |
| `alert_deliveries` | Попытки доставки уведомления |
| `timeperiods` | Периоды времени (для эскалаций/обслуживания) |
| `maintenance_windows` | Окна обслуживания |
| `event_suppressions` | Правила подавления событий |
| `event_correlations` | Правила корреляции событий (таблица, движок частично) |
| `escalations`, `escalation_steps` | Эскалации и их шаги (таблицы, движок не подключён) |
| `notification_templates` | Шаблоны сообщений |
| `event_tags` | Теги событий |
| `retention_policies` | Политики хранения (history/trends/compression/downsampling) |
| `retention_bindings` | Привязка политики к scope (global/group/item) |
| `preprocessing_state` | Персистентное состояние stateful-шагов предобработки (delta/delta_per_second/throttling) |
| `worker_leases` | Лизинги worker'ов (fencing tokens) для шардирования опроса |

---

## 3. Схема метрик (TimescaleDB)

| Таблица | Тип значения |
|---------|-------------|
| `history` | float |
| `history_uint` | unsigned integer |
| `history_str` | короткие строки |
| `history_text` | длинный текст |
| `history_log` | логи |

Тренды: `trends` (float) и `trends_uint` (integer) — почасовые агрегаты min/avg/max/num.

Downsampling: `trends_daily`/`trends_weekly` (float) и `trends_daily_uint`/`trends_weekly_uint`
(unsigned) — более грубые агрегаты часовых трендов для долгого хранения. Downsampling
выполняется только если включён флагом `downsample_enabled` в retention-политике.

Все метрические таблицы — **гипертаблицы** (партиционирование по `clock`).

---

## 4. Retention-политики

- история: 90 дней (`drop_created_before`);
- тренды: 365 дней.

Реализуются политиками TimescaleDB (миграция `00007`), плюс фоновый `housekeeper`
чистит события/аудит/закрытые проблемы.

## 4.1 Сжатие (compression)

TimescaleDB native compression включён для всех `history*`/`trends*` (миграция `00013`):

- `compress_segmentby = 'itemid'`, `compress_orderby = 'clock DESC'`;
- политика сжатия: history — через 7 дней, trends — через 30 дней.

Так как временная ось — целочисленная (epoch-секунды), `compress_after` задаётся целым
числом секунд (604800 / 2592000), а не интервалом.

> Поле `compression_days` в `retention_policies` пока информационное: сжатие задаётся
> глобально (миграция `00013`), per-policy сжатие не применяется.

## 4.2 Индексы

- `idx_history_itemid_clock`, `idx_history_uint_itemid_clock` — выборка истории;
- `idx_problem_open (r_eventid, eventid DESC)` — открытые проблемы;
- `idx_events_clock (clock DESC)` — последние события;
- `idx_auditlog_clock (clock DESC)` — журнал аудита;
- `idx_alerts_status_next (status, next_attempt_at)` — очередь уведомлений.

---

## 5. Миграции

Встроенные миграции (goose-совместимые) в `OmnyServer/internal/store/migrations`,
применяются автоматически при старте сервера. Версии `00001`–`00022`:

| Версия | Содержимое |
|--------|-----------|
| `00001` | hosts, items, groups, interface, applications, templates, history*/trends* |
| `00002` | triggers, functions, events, problem |
| `00003` | template_links, autoreg_host, discovery_rule, dchecks, dhosts, lld_rule, item_discovery |
| `00004` | timestamps для templates |
| `00005` | dashboards, widget, services |
| `00006` | users, auditlog |
| `00007` | retention-политики TimescaleDB |
| `00008` | item_state (freshness/availability) |
| `00009` | alerting-таблицы (media_types, actions, alerts, maintenance, …) |
| `00010` | subject/message в alerts |
| `00011` | template_versions, template_macros |
| `00012` | item collectors: headers, auth_ref, timeout, retries, proxy_id, security_profile_id |
| `00013` | TimescaleDB compression + индексы (problem/events/auditlog) |
| `00014` | retention_policies, retention_bindings, trends_daily, trends_weekly |
| `00015` | alerting: escalation_id, escalation_step, op_type/send_to/recovery, escalation step fields |
| `00016` | templateid на triggers |
| `00017` | items.hostid nullable (template items) |
| `00018` | trends_daily_uint, trends_weekly_uint (downsampling unsigned) |
| `00019` | correlation columns + correlation_state + event_correlation_links + suppression fields |
| `00020` | LLD: item/trigger prototypes, lld_filters, lld_overrides, discovered_objects, lld_runs, grace_period |
| `00021` | lld_rule timestamps |
| `00022` | preprocessing_state (stateful-шаги предобработки) |
| `00023` | идемпотентность: unique-индексы trends/alerts.dedupe_key |
| `00024` | template_import_reports (отчёты XML-импорта) |
| `00025` | worker_leases (fencing tokens для шардирования) |
| `00038` | Задания на уведомления и операции открытия |
| `00039` | Завершение заданий при удалении триггера и подтверждения получателей эскалации |
| `00040` | Поколение и срок владения доставкой, уникальность итога выдачи |
| `00041` | Активный шаг эскалации в `alerts.active_step_id` |

`alerts.next_attempt_at` хранит срок следующей попытки в Unix-секундах.
`delivery_generation` растёт при каждой выдаче. Пустой `delivery_lease_until`
означает отсутствие владельца. Аренда допустима только при статусе 0.
Старые строки получают поколение 0 без аренды, сохраняют расписание
и историю. Пустой `idempotency_key` заполняется при первой выдаче.
В `alert_deliveries` старые поколения остаются NULL. Частичный уникальный
индекс по паре `(alertid, delivery_generation)` защищает новые итоги.
Повторение номера попытки или шага допустимо. Аренда заданий постановки
в `alert_event_jobs` управляется независимо.

Поле `alerts.active_step_id` ссылается на `escalation_steps.stepid`.
Вместе с последним успешным `deliveryid` этого шага оно определяет
начатый цикл. Отметка сама по себе не подтверждает доставку адресату.
Для старых записей без отметки сервер учитывает сохранённые подтверждения
из `escalation_recipient_progress` по номеру шага в той же схеме.
История успехов и ключи повторов по-прежнему используют номер шага.
Для независимого учёта доставок задавайте шагам разные номера.

### Обновление основной БД с v0.2.1

1. Сохраните конфигурацию и резервную копию основной БД с TimescaleDB.
   Проверьте восстановление на отдельной БД. Сверьте свободное место,
   сроки хранения и запас очередей агентов и прокси на время паузы.
2. Остановите все старые процессы `worker` и `all`. При работающем приёме
   подтверждённые метрики и продолжения остаются в БД, растёт `ingest_jobs`.
   Оценка триггеров и доставка задержатся. Если приём также остановлен,
   действуют ограничения локальных буферов отправителей. Повторная оценка
   после паузы использует текущее состояние триггера.
3. Запустите один новый OmnyServer с доступом к основной БД, например в роли
   `api`. При подключении он применит встроенные `up.sql` под блокировкой
   мигратора. Проверьте по одной записи `00038_alert_event_jobs`,
   `00039_alert_progress`, `00040_alert_delivery_lease` и
   `00041_active_escalation_step` в `schema_migrations`.
   Миграция 00041 добавляет внешний ключ на `escalation_steps` и строит
   частичный индекс на `alerts`. Учитывайте блокировку этих таблиц.
   Миграция 00040 требует исключительной блокировки таблиц уведомлений
   и истории, проверки ограничений и построения индекса по истории.
   Время зависит от объёма данных и активных транзакций. Проверьте запас
   места для индекса и WAL. Не смешивайте версии обработчиков. Миграция 00039 меняет
   ограничение итогов в `alert_event_jobs` и проверяет существующие строки.
   На время транзакции ей нужна исключительная блокировка этой таблицы.
   Создание внешнего ключа на `alerts` может ждать завершения записей.
   Планируйте паузу с учётом размера очереди и длительных транзакций.
   Существующие операции и история доставок сохраняются. Рост зависит
   от числа открытий, размера сообщений и количества адресатов шагов.
4. Запустите обновлённые обработчики. Проверьте [очередь](docs_server.md),
   контрольное открытие и доставку. Гарантия начинается с транзакций открытия
   новой версии. Старый обработчик даже на обновлённой БД не пишет задания.
   Дополнительные параметры конфигурации не нужны.

Для проверки старых открытых проблем без уведомления используйте выборку
кандидатов. Сверьте время обновления, обслуживание, правила и связи
корреляции вручную. Отсутствие записи не доказывает потерю, автоматической
массовой рассылки нет.

```sql
SELECT p.eventid, p.objectid, to_timestamp(p.clock) AS opened
FROM problem p
WHERE p.r_eventid IS NULL
  AND NOT EXISTS (SELECT FROM alert_event_jobs j WHERE j.eventid=p.eventid)
  AND NOT EXISTS (SELECT FROM alerts a WHERE a.eventid=p.eventid)
ORDER BY p.clock LIMIT 100;
```

Для отката остановите новые обработчики, дождитесь завершения сетевых вызовов и сохраните
БД вместе с очередью. Верните предыдущий бинарник без удаления таблиц и
изменения версий миграций. Старый сервер не разбирает задания и не защищает
от устаревшей доставки. Для сохранения гарантий оставьте старые обработчики
остановленными и контролируйте накопление данных. При возврате обновлённого
сервера проверьте выдачу после истечения аренды и остаток операций.
Длительная работа старого housekeeper не учитывает незавершённые задания.

Новый housekeeper хранит конечные решения 30 дней. Незавершённые задания
и ожидающие доставки защищают исходное событие и закрытую проблему от
очистки по возрасту. Операции удаляются при постановке или закрытии.
