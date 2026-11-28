# Issue 04: TLS/PSK/mTLS для агентов и сервисов

Сервисы: **OmnyServer**, **OmnyAgent**, **OmnyProxy**, **OmnyGateway**, **OmnyPkg**.

## Статус

**Реализовано** (task_10): TLS/PSK/mTLS, secret management, rate limit, RBAC.

## Реализовано

1. **TLS/PSK** для пассивного (10050) и активного (10051) режимов агента.
2. **mTLS** для gRPC server↔proxy↔gateway.
3. **Secret references** — секреты через `psk_file`/`psk_env`, не plaintext.
4. **Production profile** — `profile: production` отклоняет `unencrypted`-режим.
5. Helpers `OmnyPkg/protocol/tls.go`: `ServerTLSConfig`/`ClientTLSConfig` (`unencrypted`/`psk`/`cert`).

## Ограничение (важно)

PSK-транспорт реализован как TLS с **детерминированным Ed25519-сертификатом**,
выведенным из PSK identity+secret (взаимная аутентификация при совпадении секрета).

Конфигурация (`tls_connect: psk`, `tls_psk_identity`, `tls_psk_file`) и формат секрета
(hex) **совместимы с Zabbix**, но на wire-уровне это НЕ нативные TLS-PSK cipher suites
(их нет в Go `crypto/tls`). Поэтому это **не wire-совместимо** с `zabbix_agent2` на
уровне PSK-рукопожатия.

## Не сделано (если нужна полная совместимость)

- Нативные TLS-PSK cipher suites (RFC 4279) для wire-совместимости с `zabbix_agent2`/Zabbix Server.
- Интеграционные тесты с реальным `zabbix_agent2` (PSK identity+secret).

## Затрагивает

- `OmnyPkg/protocol/tls.go` — helpers TLS/PSK.
- `OmnyServer/internal/poller` — TLS-клиент к агентам.
- `OmnyServer/internal/trapper` — TLS-сервер для активных агентов.
- `OmnyAgent/internal/agent` — TLS в listener и active scheduler.
- `OmnyProxy/internal/sender` — mTLS к серверу.
- `OmnyGateway/cmd/omny-gateway` — mTLS gRPC.
