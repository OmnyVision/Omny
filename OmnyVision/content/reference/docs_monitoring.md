# Omny — Объекты мониторинга

Что мониторит Omny в текущей реализации и какие типы элементов данных поддерживаются.

---

## 1. Объекты мониторинга

**Хосты (hosts)** — мониторимый объект: сервер, ВМ, контейнер. У хоста есть:

- техническое имя и отображаемое имя;
- статус: `monitored` / `unmonitored`;
- привязка к шаблонам (опционально).

**Шаблоны (templates)** — переиспользуемые наборы, привязываемые к хостам.

---

## 2. Элементы данных (items)

Элемент данных — конкретная метрика с ключом, типом, интервалом опроса (`delay`) и типом
значения.

### Поддерживаемые типы элементов

| Тип | Описание | Как работает |
|-----|----------|-------------|
| **Zabbix agent (passive)** | Пассивный опрос агента | сервер → агент, порт 10050, JSON + plain-fallback |
| **Zabbix agent (active)** | Активные данные от агента | агент → сервер, порт 10051 |
| **Simple check** | Проверка TCP-порта | `net.tcp.port[host,port]` |
| **Trapper** | Приём данных от `zabbix_sender`/скриптов | порт 10051 |
| **Internal** | Метрики самого Omny | `omny[...]` |
| **HTTP agent** | HTTP-запрос (GET/POST) | `params.url/method/headers/body`, проверка статуса, лимит ответа |
| **Calculated** | Выражение над значениями | `params.expression`, напр. `last(system.cpu.util) * 2` |
| **Aggregate** | Агрегация по хостам | `params.function` (min/max/avg/sum/count/last) + `params.key` |
| **Dependent** | Значение из master-элемента | `master_item_id` |
| **SNMP** | SNMP polling (GET/WALK/BULK, v1/v2c/v3) | через omny-gateway gRPC, `params.oid/version/community/...` |

### Capability matrix

| Тип | timeout | retries | auth_ref | proxy | циклы/глубина | классификация ошибок |
|-----|:---:|:---:|:---:|:---:|:---:|:---:|
| agent (0) | ✅ | — | — | — | — | network (retryable) |
| simple (3) | ✅ | — | — | — | — | network |
| internal (5) | — | — | — | — | — | — |
| SNMP (1) | ✅ | — | — | — | — | network/config |
| HTTP (19) | ✅ | ✅ | — | — | — | network (retryable) / config |
| calculated (15) | — | — | — | — | лимит токенов/функций | eval |
| aggregate (16) | — | — | — | — | — | eval |
| dependent (18) | — | — | — | — | детект циклов + глубина 16 | config/eval |

> `auth_ref` и `proxy_id` объявлены в модели, но пока не резолвятся (нет secret store и
> proxy-маршрутизации) — см. issue_02. SSH/Telnet/IPMI — вторая волна.

### Типы значений

| Тип | Хранение |
|-----|----------|
| Numeric (float) | `history` |
| Numeric (unsigned) | `history_uint` |
| Character | `history_str` |
| Text | `history_text` |
| Log | `history_log` |

---

## 3. Метрики, доступные через агент

Нативный `omny-agent` (совместим с `zabbix_agent2`) отдаёт:

| Ключ | Метрика |
|------|---------|
| `agent.ping` | Доступность агента |
| `agent.version` | Версия агента |
| `agent.hostname` | Имя хоста |
| `system.hostname` | Имя хоста |
| `system.uname` | ОС + архитектура |
| `system.uptime` | Аптайм (сек) |
| `system.cpu.count` | Количество CPU |
| `system.cpu.util` | Загрузка CPU (%) |
| `vm.memory.size[total]` | Всего памяти |
| `vm.memory.size[available]` | Доступная память |
| `vm.memory.size[used]` | Используемая память |
| `vm.memory.size[pused]` | Использование памяти (%) |
| `vfs.fs.size[/,total]` | Размер ФС |
| `vfs.fs.size[/,free]` | Свободно на ФС |
| `vfs.fs.size[/,used]` | Занято на ФС |
| `vfs.fs.size[/,pfree]` | Свободно на ФС (%) |
| `proc.num[<name>]` | Количество процессов |

---

## 4. История и тренды

- **История** — сырые значения (retention по умолчанию 90 дней).
- **Тренды** — почасовые агрегаты min/avg/max (retention 365 дней).

---

## 5. Что ещё не реализовано

SSH/Telnet/IPMI, веб-сценарии, лог-мониторинг — см.
[issue/issue_02_backlog.md](issue/issue_02_backlog.md).
