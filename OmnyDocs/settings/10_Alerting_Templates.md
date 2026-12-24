# Настройка алертинга и шаблонов

Как работать с шаблонами, действиями, медиа-типами, окнами обслуживания и
уведомлениями через REST API и веб-интерфейс.

Все запросы ниже — к `/api/v1` с заголовком `Authorization: Bearer <JWT>`.
Запись (`POST`/`PUT`/`DELETE`) доступна только роли `admin`.

---

## 1. Шаблоны (templates)

Шаблон — переиспользуемый набор конфигурации с наследованием, макросами и версиями.

### Создание и наследование

```bash
# создать шаблоны
curl -X POST /api/v1/templates -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' -d '{"name":"Linux base","description":"..."}'
curl -X POST /api/v1/templates -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' -d '{"name":"Linux base + DB"}'

# связать child -> parent (наследование)
curl -X POST /api/v1/templates/$CHILD/links -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' -d '{"parent_templateid":$PARENT}'
```

### Макросы

```bash
# задать макрос {$PORT} = 5432
curl -X POST /api/v1/templates/$ID/macros -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' -d '{"macro":"{$PORT}","value":"5432"}'
```

Макросы раскрываются в `name` и `key` элементов. Приоритет: parent → child (child
переопределяет parent). Циклическое наследование отклоняется.

### Effective config

```bash
curl /api/v1/templates/$ID/effective -H 'Authorization: Bearer $TOKEN'
```

Возвращает итоговые макросы (с `origin`) и элементы после наследования.

### Версии

```bash
# создать версию (snapshot макросов)
curl -X POST /api/v1/templates/$ID/versions -H 'Authorization: Bearer $TOKEN'

# опубликовать / откатить
curl -X POST /api/v1/templates/$ID/versions/$V/publish -H 'Authorization: Bearer $TOKEN'
curl -X POST /api/v1/templates/$ID/versions/$V/rollback -H 'Authorization: Bearer $TOKEN'
```

`publish` делает версию опубликованной (архивируя остальные); `rollback` восстанавливает
указанную версию как опубликованную.

---

## 2. Медиа-типы (media types)

Каналы доставки уведомлений: `webhook`, `smtp`, `script`.

```bash
# webhook
curl -X POST /api/v1/mediatypes -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"Ops webhook","type":"webhook","config":{"url":"https://hooks.example.com/x"}}'

# smtp
curl -X POST /api/v1/mediatypes -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"Mail","type":"smtp","config":{"server":"smtp.example.com:587","from":"omny@example.com","username":"...","password":"..."}}'

# script (выключен по умолчанию — включить явно)
curl -X POST /api/v1/mediatypes -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"Script","type":"script","config":{"command":"/usr/local/bin/notify.sh","enabled":true}}'
```

Секреты (пароль SMTP, URL webhook) хранятся в `config`; не логируются.

---

## 3. Действия (actions)

Действие — правило: при событии, удовлетворяющем условиям, выполнить операции
(отправка уведомления).

```bash
# создать действие
curl -X POST /api/v1/actions -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"Notify on critical","status":0,"esc_period":"1h"}'
```

Проверьте `conditions` и `operations` через `GET /api/v1/actions/{id}`.
Создание действия через POST сохраняет только его поля. Для уведомления
о восстановлении в настройках действия нужна операция `op_type=recovery`
с каналом и активной привязкой получателя. Проверьте имя проблемы и
важность. Все условия действия объединяются по AND. Для открытия и
восстановления используйте техническое имя с точным регистром. Например,
«содержит db-» выбирает `db-01`, а `≠ db-01` выбирает `web-01`. При
отсутствии связи или пустом имени оба условия ложны.

Если триггер связан с несколькими хостами, проверьте первую связь по
`functions.functionid` с заполненным `items.hostid`. При первом успешном
планировании открытия сервер запоминает выбор, включая отсутствие связи.
После переименования или удаления восстановление использует прежнее имя.
Если снимка ещё нет, он создаётся при необходимости при планировании
восстановления. Повтор готового плана сохраняет выбранные операции.

[Порядок применения операций и флагов](../docs_triggers_events.md#45-уведомления-о-восстановлении)

---

## 4. Окна обслуживания (maintenance)

Подавляют уведомления на время плановых работ (событие/проблема сохраняются).

```bash
curl -X POST /api/v1/maintenance -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"DB upgrade","active_since":1730000000,"active_till":1730003600,"status":0}'
```

`active_since`/`active_till` — epoch-секунды (0 = без ограничения).

---

## 5. Уведомления (alerts)

Роли `config_admin` и `admin` могут повторить неудавшуюся доставку
или ускорить отложенную обычную доставку без аренды. При ответе 409
обновите список и проверьте состояние исходной проблемы. Ответ 404
означает, что уведомление не найдено. Ручной повтор сохраняет историю,
счётчик и идентификатор операции. [Описание метода](../api/events.md).

```bash
# список уведомлений
curl $BASE_URL/api/v1/alerts -H "Authorization: Bearer $TOKEN"

# повторить неудачную доставку
curl -X POST $BASE_URL/api/v1/alerts/$ALERTID/retry -H "Authorization: Bearer $TOKEN"

# попытки доставки
curl $BASE_URL/api/v1/alerts/$ALERTID/deliveries -H "Authorization: Bearer $TOKEN"
```

Статусы: `0` pending, `1` sent, `2` failed, `3` recovered. Повтор — экспоненциальный
backoff (до 5 попыток).

---

## 6. Веб-интерфейс

Страницы в сайдбаре (секция System):

- **Templates** — список/создание, effective config, макросы, версии, link parent.
- **Actions** — список/создание действий.
- **Media types** — список/создание каналов.
- **Maintenance** — окна обслуживания.
- **Alerts** — история доставки + Retry.

---

## 7. Подавление событий (suppressions)

Правила подавления уведомлений по условиям.

```bash
curl -X POST /api/v1/suppressions -H 'Authorization: Bearer $TOKEN' \
  -H 'Content-Type: application/json' \
  -d '{"name":"Ignore test env","conditions":{"host_contains":"test-"},"status":0}'
```

Условия `severity_min`, `name_contains` и `host_contains` проверяются вместе
с заданными ID, тегом и сроком действия на момент открытия. Для подавления
открытий на `db-01` задайте `{"host_contains":"db-"}`. На `web-01` и при
неизвестном имени это правило не сработает. Подавление открытия не отменяет
отдельную операцию восстановления.
