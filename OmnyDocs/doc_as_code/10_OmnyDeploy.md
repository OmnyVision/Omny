# OmnyDeploy — структура

Оркестрация развёртывания.

## Каталоги

```
OmnyDeploy/
├── docker-compose.yml           # полный стек (build из исходников)
├── docker-compose.prod.yml      # готовые образы (docker load)
├── Makefile                     # up/down/logs/ps/clean
├── config/                      # YAML-конфигурации сервисов
│   ├── omny-server.yaml
│   ├── omny-agent.yaml
│   ├── omny-proxy.yaml
│   ├── omny-gateway.yaml
│   └── omny-webservice.yaml
├── init/01_extensions.sql       # включение timescaledb
├── helm/omny/                   # Helm-чарт (минимальный)
├── observability/               # Prometheus, OTel-коллектор
└── backup/                      # физическая пара PostgreSQL и восстановление
```

`backup/logs_pair.py` предоставляет CLI и Python API. `backup/backup_session.py` контролирует три транзакции и завершение процессов во время физической копии. `backup/restore_plan.py` проверяет итоговую модель и ресурсы Docker. `backup/restore_pair.py` резервирует назначение и последовательно извлекает оба архива. `docker-compose.restore.yml` снимает публикации портов. `verify/scenarios/restore_isolation.py` проверяет отдельный проект рядом с работающим источником.

## Ключевые компоненты

- **docker-compose.yml / .prod.yml** — полный стек: postgres (TimescaleDB), nats, omny-server, omny-frontend, omny-webservice, omny-gateway, omny-proxy, omny-agent.
- **Healthcheck** — сервисы используют `/readyz` (readiness) для `depends_on: condition: service_healthy`:
  - server `:8080/readyz`, webservice `:8081/readyz`;
  - gateway `:9092/readyz`, proxy `:10053/readyz`, agent `:10055/readyz` внутри [сети мониторинга](../../OmnyDeploy/README.md#доступ-к-агенту).
- **helm/** — минимальный chart (postgres/nats/server/frontend), readinessProbe на `/readyz`.
- **Секреты** — через `${VAR}`/env (`POSTGRES_PASSWORD`, `JWT_SECRET`), не в YAML.
