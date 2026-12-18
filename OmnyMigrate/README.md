# OmnyMigrate

CLI миграции с Zabbix. Модуль: `omny.dev/migrate`.

## Команды

- `templates` — импорт XML-шаблонов Zabbix 5.x–7.x (парсер + маппинг типов, вывод JSON).
- `config` — импорт конфигурации (хосты, элементы, триггеры) из БД Zabbix (PostgreSQL) в Omny через REST API + маппинг `itemid`.
- `history` — перенос истории (`history*`/`history_uint`) с маппингом `itemid` в Omny.
- `validate` — сверка хостов, элементов и триггеров по полям; с checkpoint также сверяется числовая история.

## Запуск на стенде

OmnyMigrate выполняет одну команду и завершает работу. Для запуска в контейнере из корня репозитория соберите образ и подключите каталог с XML.

```sh
docker build -f OmnyMigrate/Dockerfile -t omny-migrate:local .
docker run --rm -v "$PWD/import:/data:ro" omny-migrate:local templates -file /data/template.xml
```

Для переноса конфигурации и истории подключите доступный для записи каталог для mapping и checkpoint. Укажите адреса БД и API, доступные из контейнера. Файл токена подключите только для чтения.

## Локальный запуск

Из корня репозитория перейдите в `OmnyMigrate`. Положите XML в `template.xml`, сохраните токен OmnyServer в `$HOME/.omny/token` с правами `0600`. Для доступа к БД Zabbix используйте учётную запись с правом чтения.

```bash
cd OmnyMigrate
export ZABBIX_DSN="postgres://reader:June_82mL@127.0.0.1:5433/zabbix?sslmode=disable"
export OMNY_URL="http://127.0.0.1:8080"
go build -o omny-migrate ./cmd/omny-migrate

# Импорт шаблонов (XML)
./omny-migrate templates -file template.xml

./omny-migrate config --zabbix-dsn "$ZABBIX_DSN" --omny-url "$OMNY_URL" --token-file "$HOME/.omny/token" --mapping mapping.json
./omny-migrate history --zabbix-dsn "$ZABBIX_DSN" --omny-url "$OMNY_URL" --token-file "$HOME/.omny/token" --mapping mapping.json --checkpoint job.json --from 1704067200 --till 1704153600
./omny-migrate validate --zabbix-dsn "$ZABBIX_DSN" --omny-url "$OMNY_URL" --token-file "$HOME/.omny/token" --mapping mapping.json --checkpoint job.json
```

Три команды принимают токен из `--token-file` или `OMNY_TOKEN`. Файл имеет приоритет. Ошибка чтения и пустой файл останавливают команду. Без обоих параметров CLI обращается анонимно. Для рабочего контура используйте HTTPS. Редиректы отключены. При HTTP 401 обновите токен. Для записи при HTTP 403 проверьте роль `config_admin` или `admin`. Для `validate` достаточно прав чтения.

## Результат и возобновление переноса

1. Выберите постоянный каталог для mapping, checkpoint, файла снимка и отчёта. В Docker смонтируйте каталог как том. По умолчанию checkpoint находится в `<mapping>.checkpoint`. Один исполнитель удерживает файловую блокировку на время команды.
2. CLI проверяет поддержку подтверждений, UUID базы назначения и доступ на запись. Затем в одной транзакции PostgreSQL `REPEATABLE READ` выгружает `history` и `history_uint` порциями в локальный JSONL. Время выбирается в границах `[from,till)`; пропущенный `till` фиксируется при первом запуске. Строки с одинаковыми координатами получают отдельные порядковые номера. Для снимка требуется место на диске по объёму выгрузки.
3. Каждая запись получает ID из номера строки снимка и ID операции. После подтверждения непрерывной части партии CLI атомарно сохраняет позицию. При `retry`, пропавшем ACK, сетевой ошибке или отказе доступа повторите ту же команду с теми же файлами и диапазоном. Токен можно заменить. Новый checkpoint создаёт новую операцию со своими ID.
4. При `--checkpoint job.json` в `job.json.report.jsonl` записываются номер строки, исходный itemid, тип, время и причина пропуска или отказа. `missing_mapping` считается пропуском, `rejected` даёт ненулевой код завершения. Счётчики `stored`, `skipped`, `rejected` относятся к исходным строкам. Старое ядро без контракта подтверждений останавливает команду до передачи данных. Если ранее оборвался импорт старым CLI, сначала сверьте затронутый диапазон.
5. Запустите `validate` с теми же mapping и checkpoint. Для каждого сопоставленного элемента сверяются число точек и SHA-256 от типа, времени, наносекунд и числового значения в том же интервале. Лишняя точка у этого элемента тоже даёт расхождение. Сверка конфигурации использует актуальные исходные объекты, а сверка истории — зафиксированный снимок. Ненулевой код и отчёт указывают на несовпадения. Для обновившегося источника выбирайте новый неперекрывающийся интервал.

## Проверка

```bash
gofmt -l . && go vet ./... && go test ./...
```
