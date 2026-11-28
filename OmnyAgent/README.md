# OmnyAgent

Нативный агент Omny, совместимый по протоколу с `zabbix_agent2`. Модуль: `omny.dev/agent`.

## Реализовано

- Пассивный режим (порт 10050): JSON + plain-fallback, `ZBX_NOTSUPPORTED`, `AllowKey`/`DenyKey`.
- Активный режим (порт 10051): handshake `active checks` → `agent data`, `RefreshActiveChecks`.
- Плагинная архитектура (in-process registry; go-plugin — поверх позже).
- Встроенные плагины: `agent.*`, `system.*`, `vm.memory.size`, `vfs.fs.size`, `proc.num`.
- Платформенные метрики: darwin + linux (uptime, память, ФС, процессы).
- Конфигурация YAML (`Server`, `ServerActive`, `Hostname`, `HostMetadata`, `ListenPort`, `Timeout`, `AllowKey`, `DenyKey`).

## Запуск

```bash
CGO_ENABLED=1 go build -o omny-agent ./cmd/omny-agent
./omny-agent -config /path/to/agent.yaml
```

Для сборки агента на Linux и macOS нужны `CGO_ENABLED=1` и компилятор C для целевой платформы. SQLite встроен в бинарник. Путь к постоянному каталогу задаёт `QueueDir` (по умолчанию `/var/lib/omny-agent`), предел полезных данных в байтах — `QueueBytes` (256 МиБ). При локальном запуске задайте каталог, доступный пользователю агента. Отдельная квота того же размера покрывает отклонённые сообщения и их причины в байтах UTF-8. При заполнении обеих квот учитываемые данные занимают до `2 × QueueBytes` (512 МиБ при настройках по умолчанию). Для файла SQLite, журнала транзакций и метаданных нужно дополнительное место. Состояние очереди доступно через `/status`.

## Проверка

```bash
gofmt -l . && CGO_ENABLED=1 go vet ./... && CGO_ENABLED=1 go test ./...
CGO_ENABLED=1 go test -race ./...
```

## Что дальше

Плагины интеграций (postgres/mysql/redis/docker/kubernetes/mongodb), лог-мониторинг
(`log[...]`/`logrt[...]`), TLS/PSK, deb/rpm-пакеты, systemd-юнит, Docker-образ.

Статус: ядро реализовано. Задача: `../OmnyDocs/task/5.task_OmnyAgent.md`
