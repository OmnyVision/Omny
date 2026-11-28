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
└── backup/                      # резервное копирование (заготовка)
```

## Ключевые компоненты

- **docker-compose.yml / .prod.yml** — полный стек: postgres (TimescaleDB), nats, omny-server, omny-frontend, omny-webservice, omny-gateway, omny-proxy, omny-agent.
- **Healthcheck** — сервисы используют `/readyz` (readiness) для `depends_on: condition: service_healthy`:
  - server `:8080/readyz`, webservice `:8081/readyz`;
  - gateway `:9092/readyz`, proxy `:10053/readyz`, agent `:10055/readyz`.
- **helm/** — минимальный chart (postgres/nats/server/frontend), readinessProbe на `/readyz`.
- **Секреты** — через `${VAR}`/env (`POSTGRES_PASSWORD`, `JWT_SECRET`), не в YAML.
