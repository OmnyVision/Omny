# Omny — Обнаружение (discovery)

Автоматическое обнаружение объектов мониторинга.

---

## 1. Сетевое обнаружение (network discovery)

Сканирование диапазонов IP и фиксация найденных хостов.

- правило задаёт **диапазон IP** (`192.168.1.1-254`, CIDR, одиночный IP) и интервал;
- проверка — TCP-соединение с портом (по умолчанию 10050);
- результат хранится в `dhosts` (статус up/down, время).

REST API: `GET/POST /discoveryrules`, `GET /discoveredhosts`.

---

## 2. Авторегистрация агентов (active agent auto-registration)

Активный агент при handshake передаёт `host` и `host_metadata`. Если хост не существует
и метаданные совпадают с правилом — хост создаётся автоматически и к нему привязывается
шаблон.

Правило авторегистрации: `host_metadata` (список токенов, например `linux nginx`) →
`host_templateid`.

REST API: `GET/POST /autoreg`.

---

## 3. Шаблоны

Шаблон — переиспользуемый набор, привязываемый к хосту. Поддерживает:

- **наследование** (parent-связи, детект циклов, merge parent → child);
- **макросы** `{$NAME}` (раскрытие в name/key элементов и description/expression триггеров);
- **элементы** (template items, `hostid = NULL`) и **триггеры** (template triggers);
- **effective config** — итоговые макросы/элементы/триггеры с `origin`;
- **версии** (create/publish/rollback, snapshot полной конфигурации).

REST API: `GET/POST /templates`, `POST /hosts/{id}/templates`, `GET /hosts/{id}/templates`,
`GET /templates/{id}/effective`, `GET/POST /templates/{id}/versions`,
`GET/POST /templates/{id}/macros`, `POST/DELETE /templates/{id}/links`.

---

## 4. Low-level discovery (LLD)

Автоматическое создание items/triggers из динамических данных (диски, интерфейсы,
контейнеры). Pipeline: discovery item → JSON → макросы → фильтры → overrides →
материализация → grace period.

- **Правило** (`/lld/rules`): hostid, discovery key, grace period.
- **Прототипы** (`item_prototypes`, `trigger_prototypes`): name/key с `{#MACRO}`.
- **Фильтры** (`lld_filters`): `matches`/`not_matches`/`exists`/`not_exists`.
- **Overrides** (`lld_overrides`): переопределение параметров по условию.
- **Идемпотентность**: `discovery_key = hash(macro_values)` — повторный запуск не создаёт дублей.
- **Grace period**: исчезнувший объект → `stale`, удаляется после окна.
- **Origin**: каждый объект хранит `macro_values` и `discovery_key`.

REST API: `GET/POST /lld/rules`, `GET/PUT/DELETE /lld/rules/{id}`,
`POST /lld/rules/{id}/run`, `GET /lld/rules/{id}/runs`,
`GET/POST /lld/rules/{id}/item-prototypes`, `GET/POST /lld/rules/{id}/trigger-prototypes`,
`GET/POST /lld/rules/{id}/filters`, `GET/POST /lld/rules/{id}/overrides`,
`GET /discovered-objects`.

---

## 5. Что ещё не реализовано

Импорт LLD из XML-шаблонов Zabbix — см.
[issue/issue_03_lld_xml_import.md](issue/issue_03_lld_xml_import.md).
