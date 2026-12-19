<table>
  <tr>
    <td align="center" valign="middle" width="160">
      <h1 align="center"><img src=".github/assets/omny.webp" width="112" height="112" alt="Логотип Omny"><br>Omny</h1>
    </td>
    <td align="left" valign="middle" width="850">
      <p>
        <a href="https://github.com/OmnyVision/Omny/actions/workflows/ci.yml"><img src="https://github.com/OmnyVision/Omny/actions/workflows/ci.yml/badge.svg?branch=main" alt="Статус CI в main"></a>
        <a href="https://github.com/OmnyVision/Omny/actions/workflows/release.yml"><img src="https://github.com/OmnyVision/Omny/actions/workflows/release.yml/badge.svg" alt="Статус сборки релиза"></a>
      </p>
      <p>
        <a href="https://go.dev/"><img alt="Go" src="https://img.shields.io/badge/Go-007D9C?style=plastic&amp;logo=go&amp;logoColor=00ADD8&amp;labelColor=white"></a>
        <a href="https://react.dev/"><img alt="React" src="https://img.shields.io/badge/React-087EA4?style=plastic&amp;logo=react&amp;logoColor=087EA4&amp;labelColor=white"></a>
        <a href="https://www.typescriptlang.org/"><img alt="TypeScript" src="https://img.shields.io/badge/TypeScript-3178C6?style=plastic&amp;logo=typescript&amp;logoColor=3178C6&amp;labelColor=white"></a>
        <a href="https://vite.dev/"><img alt="Vite" src="https://img.shields.io/badge/Vite-6741C7?style=plastic&amp;logo=vite&amp;logoColor=646CFF&amp;labelColor=white"></a>
        <a href="https://tailwindcss.com/"><img alt="Tailwind CSS" src="https://img.shields.io/badge/Tailwind%20CSS-0E7490?style=plastic&amp;logo=tailwindcss&amp;logoColor=06B6D4&amp;labelColor=white"></a>
        <br>
        <a href="https://www.postgresql.org/"><img alt="PostgreSQL" src="https://img.shields.io/badge/PostgreSQL-336791?style=plastic&amp;logo=postgresql&amp;logoColor=336791&amp;labelColor=white"></a>
        <a href="https://github.com/timescale/timescaledb"><img alt="TimescaleDB" src="https://img.shields.io/badge/TimescaleDB-24283B?style=plastic&amp;logo=timescale&amp;logoColor=E68B00&amp;labelColor=white"></a>
        <a href="https://www.docker.com/"><img alt="Docker" src="https://img.shields.io/badge/Docker-1565C0?style=plastic&amp;logo=docker&amp;logoColor=2496ED&amp;labelColor=white"></a>
        <a href="https://kubernetes.io/"><img alt="Kubernetes" src="https://img.shields.io/badge/Kubernetes-326CE5?style=plastic&amp;logo=kubernetes&amp;logoColor=326CE5&amp;labelColor=white"></a>
        <a href="https://helm.sh/"><img alt="Helm" src="https://img.shields.io/badge/Helm-0F1689?style=plastic&amp;logo=helm&amp;logoColor=0F1689&amp;labelColor=white"></a>
      </p>
      <p>
        <a href="#локальный-запуск">Быстрый старт</a> ·
        <a href="OmnyDocs/README.md">Документация</a> ·
        <a href="OmnyDocs/docs_roadmap.md">Дорожная карта</a> ·
        <a href="https://github.com/OmnyVision/Omny/releases/latest">Последний релиз</a>
      </p>
    </td>
  </tr>
</table>

Omny — платформа мониторинга инфраструктуры. Она собирает метрики и журналы с хостов, хранит историю измерений и показывает в веб-интерфейсе, где и когда возникла проблема. Правила мониторинга можно задавать в шаблонах и применять к группам однотипных хостов.

## Как устроен мониторинг

Агент выполняет проверки на хосте и отправляет результаты серверу либо отвечает на запросы опроса. На удалённой площадке эту работу координирует прокси. Если связь с центральным сервером прервётся, прокси продолжит опрос по последней полученной конфигурации. Для Java-приложений и сетевых устройств предусмотрен шлюз с поддержкой JMX и SNMP.

Сервер записывает измерения в PostgreSQL с TimescaleDB, рассчитывает почасовые тренды и проверяет условия триггеров. События передаются через NATS JetStream. Историю, тренды и проблемы можно просматривать в веб-интерфейсе или получать через REST API.

## Локальный запуск

Для запуска из корня репозитория нужен Docker с Compose. При первом запуске создайте файл настроек из примера:

```sh
cd OmnyDeploy
cp -n .env.example .env
```

Задайте в `.env` значения `POSTGRES_PASSWORD` и `JWT_SECRET`, затем соберите и запустите стек:

```sh
docker compose up -d --build --wait
docker compose ps
```

По умолчанию веб-интерфейс доступен по адресу `http://localhost:808`, REST API — по адресу `http://localhost:8080/api/v1`. Для первого входа создайте администратора по [инструкции первого запуска](OmnyDeploy/README.md#первый-запуск).

## Запуск на стенде

Для запуска из готовых образов используйте [инструкцию OmnyDeploy](OmnyDeploy/README.md#запуск-на-стенде). Для приёма журналов ВМ подключите [OmnyLogs](OmnyLogs/README.md#запуск-на-стенде). В базовую конфигурацию входят сервер, интерфейс, агент, прокси, шлюз, сервис отчётов, PostgreSQL и NATS.

## Проверка работы

Выполните `curl -i http://127.0.0.1:8080/readyz`. При готовности сервер вернёт HTTP 200 и `{"status":"ready"}`. После входа создайте хост с именем из `Hostname` агента и назначьте активный элемент `agent.ping`. В последних данных ожидается значение `1`.

## Что находится в репозитории

| Компонент | Назначение |
| --- | --- |
| [OmnyServer](OmnyServer/README.md) | Планирование проверок, хранение метрик, триггеры, события и REST API |
| [OmnyAgent](OmnyAgent/README.md) | Сбор метрик и журналов на хостах, активные и пассивные проверки |
| [OmnyLogs](OmnyLogs/README.md) | Приём файловых журналов от агентов и прокси, хранение в отдельной PostgreSQL и чтение через API |
| [OmnyProxy](OmnyProxy/README.md) | Сбор данных на удалённых площадках и передача результатов серверу |
| [OmnyGateway](OmnyGateway/README.md) | Чтение JMX через Jolokia и приём SNMP traps |
| [OmnyFrontend](OmnyFrontend/README.md) | Веб-интерфейс на React и TypeScript |
| [OmnyWebservice](OmnyWebservice/README.md) | PDF-отчёты и внешние интеграции |
| [OmnyMigrate](OmnyMigrate/README.md) | Утилита миграции с Zabbix, включая импорт XML-шаблонов |
| [OmnyPkg](OmnyPkg/README.md) и [OmnyProto](OmnyProto/README.md) | Общие Go-пакеты и gRPC-контракты сервисов |
| [OmnyDeploy](OmnyDeploy/README.md) | Docker Compose, Helm-чарт, конфигурации и скрипты настройки мониторинга |
| [OmnyDocs](OmnyDocs/README.md) | Архитектура, справочник API и руководства по компонентам |

## Развитие Omny

[Дорожная карта](OmnyDocs/docs_roadmap.md) описывает этапы и сценарии проверки. В [целевой архитектуре](OmnyDocs/docs_target_architecture.md) показано, как связать распределённый сбор, хранение и анализ инцидентов. Устройство выпущенной версии описано в [обзоре архитектуры](OmnyDocs/Architecture.md).

## Участие в разработке

[Руководство для участников](CONTRIBUTING.md) · [Правила общения](CODE_OF_CONDUCT.md) · [Сообщить об уязвимости](SECURITY.md)

## Лицензия

Собственный код Omny распространяется на условиях [GNU Affero General Public License версии 3](LICENSE) (`AGPL-3.0-only`). Это разрешение распространяется на всю историю собственного кода проекта, включая [исходники v0.2.0](https://github.com/OmnyVision/Omny/tree/v0.2.0). Для ранее опубликованных архивов без файла лицензии применим [этот же текст](https://github.com/OmnyVision/Omny/blob/main/LICENSE).

Если вы изменили Omny и с вашей версией взаимодействуют пользователи по сети, предоставьте им заметную возможность бесплатно получить соответствующие исходники именно этой версии, включая ваши изменения. Подробные условия изложены в разделе 13 лицензии.

Сторонние материалы сохраняют свои лицензии, включая [шрифты DejaVu](OmnyWebservice/internal/report/fonts/LICENSE.txt). При распространении сборок сохраняйте применимые уведомления и условия зависимостей.
