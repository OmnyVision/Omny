# OmnyGateway

Шлюз предоставляет gRPC `GatewayService` для опроса JMX и SNMP и принимает SNMP traps по UDP. Конфигурацию задают YAML-файлом через `-config`.

## Запуск на стенде

Порты и правила задаются в [omny-gateway.yaml](../OmnyDeploy/config/omny-gateway.yaml). Внутри сети Compose адрес gRPC — `omny-gateway:9091`. Для передачи ловушек на сервер настройте правила ниже. Подготовьте [окружение Compose](../OmnyDeploy/README.md#быстрый-старт) и выполните из корня репозитория

```sh
cd OmnyDeploy
docker compose up -d --build omny-server omny-gateway
docker compose ps omny-gateway
```

## Локальный запуск

Из корня репозитория запустите шлюз с непривилегированным UDP-портом.

```sh
cd OmnyGateway
mkdir -p "$HOME/.omny"
cat > "$HOME/.omny/gateway.yaml" <<'EOF'
grpc_listen: "127.0.0.1:9091"
snmptrap_listen: "127.0.0.1:10162"
health_listen: "127.0.0.1:9092"
EOF
go run ./cmd/omny-gateway -config "$HOME/.omny/gateway.yaml"
```

Проверьте `curl http://127.0.0.1:9092/readyz`. При готовности ожидается HTTP 200 и `{"status":"ready"}`. Запросы gRPC возвращают значение опрашиваемого атрибута или ошибку. Для UDP-ловушек проверяйте счётчики и историю элемента на сервере.

## Доставка traps

На OmnyServer создайте хост и элемент типа trapper с подходящим типом данных. Укажите техническое имя хоста и ключ элемента в правиле. Пример для устройства с адресом 192.0.2.15 и беззнакового счётчика:

```yaml
grpc_listen: ":9091"
snmptrap_listen: ":162"
health_listen: ":9092"
traps:
  server: omny-server:10051
  queue_path: /var/lib/omny-gateway/traps.db
  queue_capacity: 4096
  rules:
    - source: 192.0.2.15
      oid: "1.3.6.1.4.1.55555.1"
      host: switch-15
      key: trap.counter
      type: uint
```

`source` принимает IP или CIDR. Для каждого OID сначала выбирается точный IP, затем самый длинный подходящий префикс. Совпадающие правила одного приоритета останавливают запуск. Сопоставление использует IP отправителя, видимый в UDP-сокете шлюза. При NAT указывайте адрес после трансляции. Доступны типы `uint`, `float` и `string`. Для строки из OctetString нужна корректная UTF-8. Без правил шлюз только считает входящие датаграммы.

Для включённых правил очередь на диске хранит адрес, исходный OID, время и неизменяемый `sample_id`. На каждый элемент отправляется `sender data`. Шлюз проверяет `batch_id`, `sample_id` и статус ответа. При `stored` запись подтверждается, при `rejected` фиксируется причина, при `retry` или потере ответа отправка повторяется. Compose сохраняет файл очереди в томе `gateway_queue`. Предел в записях действует и для недоступного сервера. При переполнении отбрасывается новое значение. Потеря UDP до приёмника возможна. Для защищённого trapper настройте `traps.tls` согласно режиму приёма OmnyServer.

На порту `health_listen` доступны `/healthz`, `/readyz` и `/metrics`. Счётчики `omny_gateway_traps_*_total` показывают датаграммы, совпадения правил, неизвестные источник и OID, ошибки типа, переполнение, ошибки хранилища и транспорта, повторы, отказы и подтверждённые записи. Счётчики начинаются с нуля при запуске процесса.

## Jolokia

По умолчанию используется HTTP, лимит декодированного тела 1 МиБ и тайм-аут 5 секунд. Пример HTTPS с собственным CA:

```yaml
jolokia:
  scheme: https
  ca_file: /cert/jolokia-ca.pem
  max_response_bytes: 1048576
```

Для HTTPS без `ca_file` используются системные доверенные CA. Проверяется имя сервера. Редирект возвращается как HTTP-ошибка. Форматы значений и причины отказов описаны в [контракте GatewayService](../OmnyDocs/api/services.md).

## Проверка

```sh
go vet ./...
go test -race ./...
```
