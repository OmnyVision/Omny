# OmnyAgent — структура кода

Модуль: `omny.dev/agent`. Нативный агент.

## Каталоги

```
OmnyAgent/
├── cmd/omny-agent/main.go       # точка входа
├── internal/
│   ├── agent/
│   │   ├── listener.go          # пассивный режим (10050)
│   │   └── active.go            # активный режим (10051)
│   ├── config/                  # YAML-конфигурация
│   ├── plugin/
│   │   ├── plugin.go            # интерфейс Plugin, Registry, ParseKey, MatchKey
│   │   ├── system.go            # agent.*, system.*
│   │   ├── metrics.go           # vm.memory.size, vfs.fs.size, proc.num
│   │   ├── sysinfo.go           # sysHostname
│   │   ├── sysinfo_darwin.go    # метрики macOS
│   │   └── sysinfo_linux.go     # метрики Linux
│   └── version/                 # версия агента
└── Dockerfile
```

## Ключевые компоненты

- **Registry** — диспетчеризация ключей по плагинам.
- **Listener** — пассивный режим: JSON + plain-fallback, `AllowKey`/`DenyKey`.
- **Scheduler** — активный режим: `active checks` → `agent data`.
- **Health** — `/healthz` (liveness) и `/readyz` (readiness: TCP-проверка порта `ListenPort`) на `HealthListen` (по умолчанию `:10055`).

## Плагины

| Плагин | Ключи |
|--------|-------|
| AgentPlugin | `agent.ping`, `agent.version`, `agent.hostname` |
| SystemPlugin | `system.hostname`, `system.uname`, `system.uptime`, `system.cpu.count` |
| MemoryPlugin | `vm.memory.size[<mode>]` |
| VFSPlugin | `vfs.fs.size[<path>,<mode>]` |
| ProcPlugin | `proc.num[<name>]` |
