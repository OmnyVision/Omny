# Хранилище JetStream

По умолчанию чарт создаёт один PVC `<release>-nats-data` на 10Gi и монтирует его в `/data`. Один экземпляр NATS использует стратегию обновления `Recreate`. Во время замены pod сервис кратковременно недоступен.

| Параметр `nats.persistence` | Значение по умолчанию | Назначение |
| --- | --- | --- |
| `enabled` | `true` | При `false` JetStream хранит данные в контейнере. При замене pod сообщения и позиции потребителей теряются. |
| `size` | `10Gi` | Запрос места для управляемого PVC. |
| `storageClass` | `""` | Пустое значение использует класс кластера по умолчанию. |
| `existingClaim` | `""` | Имя подготовленного PVC в namespace релиза. При включённом persistence подключается этот том. Размер и класс задаёт владелец PVC. |

Для нового PVC нужен provisioner либо подходящий свободный PV с режимом ReadWriteOnce. NATS работает с UID/GID 1000, каталог тома должен разрешать запись группе 1000. Pod становится готовым после успешного монтирования и проверки JetStream. При тайм-ауте проверьте `kubectl -n "$ns" describe pvc`, `kubectl -n "$ns" describe pod -l app="$rel-nats"` и логи контейнера NATS.

## Перенос релиза без тома

1. Запланируйте остановку. Сохраните рабочие Helm values и секреты. Определите namespace (`ns`), имя релиза (`rel`) и отдельное постоянное хранилище копии (`backup`). Подготовьте целевой PVC или проверьте наличие класса для выделения тома чартом. Остановите все приложения, которые публикуют, читают сообщения или автоматически создают streams. Оставьте старый NATS запущенным, дождитесь завершения обработки и подтверждений.
2. Подключите NATS CLI к старому экземпляру. Например, в отдельном терминале запустите `kubectl -n "$ns" port-forward "svc/$rel-nats" 14222:4222`, затем задайте `export NATS_URL=nats://127.0.0.1:14222`. Для каждого используемого аккаунта выполните в Bash со своими credentials и отдельным новым каталогом копии:

   ```bash
   set -euo pipefail
   umask 077
   mkdir "$backup"
   nats stream ls --names > "$backup/streams"
   while IFS= read -r stream; do
     dir="$backup/$stream"
     mkdir "$dir"
     nats stream info "$stream" --json > "$dir/stream.json"
     nats consumer ls "$stream" --names > "$dir/consumers"
     while IFS= read -r consumer; do
       nats consumer info "$stream" "$consumer" --json > "$dir/consumer-$consumer.json"
     done < "$dir/consumers"
     nats stream backup "$stream" "$dir/snapshot" --consumers --check
   done < "$backup/streams"
   ```

3. Установите отдельный тестовый релиз с новым пустым PVC и тем же образом NATS. Отключите прикладные сервисы. Перенаправьте CLI на этот релиз и выполните восстановление:

   ```bash
   while IFS= read -r stream; do
     nats stream restore "$backup/$stream/snapshot"
     nats stream info "$stream" --json
     nats consumer ls "$stream" --names
   done < "$backup/streams"
   ```

   Сверьте для каждого файлового stream значения `state.messages`, `first_seq`, `last_seq` из объекта `state`. Для каждого durable consumer сравните имя, пары sequence в `delivered` и `ack_floor`, а также `num_pending` и `num_ack_pending` из `nats consumer info STREAM CONSUMER --json` с сохранённым JSON. Проверьте порядок оставшихся контрольных сообщений на тестовой копии. Учитывайте сроки хранения сообщений во время окна переноса. При расхождении сохраните старый pod и разберите причину до переключения.
4. После успешной сверки остановите старый NATS. Это удаляет единственный экземпляр данных во временном контейнере. Закройте старый port-forward. Из корня OmnyDeploy выполните:

   ```bash
   kubectl -n "$ns" scale "deploy/$rel-nats" --replicas=0
   kubectl -n "$ns" wait --for=delete pod -l app="$rel-nats" --timeout=2m
   kubectl -n "$ns" rollout status "deploy/$rel-nats" --timeout=2m
   helm upgrade "$rel" ./helm/omny -n "$ns" --reset-then-reuse-values \
     --set nats.persistence.enabled=true,server.replicas=0 --wait
   kubectl -n "$ns" rollout status "deploy/$rel-nats"
   ```

   Для подготовленного пустого тома добавьте к upgrade `--set-string nats.persistence.existingClaim=ИМЯ_PVC`. Сохраняйте приложения остановленными до окончания сверки, в том числе при обновлении их Deployment тем же релизом. При обычном `helm upgrade` чарт проверяет работающий Deployment через Kubernetes API и блокирует замену старого хранилища до остановки. Для GitOps с офлайн-рендером остановку и сверку обеспечивает оператор.
5. Откройте новый port-forward к рабочему Service, проверьте выбранный адрес и повторите восстановление и сверку из шага 3 на рабочем экземпляре. Если восстановление прервалось, сверьте уже восстановленные streams и продолжите с отсутствующих. После сверки через Helm верните исходное значение `server.replicas`, затем верните клиентов на прежний Service и возобновите обработку.

## Сохранение PVC и возврат

При обновлении с тем же claim новый pod использует прежний PVC. Для ручной замены с гарантированным завершением писателя сначала уменьшите число реплик до нуля и дождитесь удаления pod, затем верните одну реплику. Управляемый PVC имеет аннотацию `helm.sh/resource-policy: keep` и сохраняется при удалении релиза и переходе на временный режим. За сохранённый и внешний claim отвечает оператор. Для повторной установки укажите имя сохранённого тома в `existingClaim`. Удаление PVC выполняется отдельно после проверки копии. Удаление namespace также удаляет его PVC, дальнейшая судьба PV зависит от reclaim policy.

Для возврата остановите клиентов. Если после переключения появились новые данные, сначала сохраните их отдельной копией. Для возврата на прежний том остановите текущий pod по шагу 4, обновите релиз версией чарта с поддержкой persistence и подключите прежний claim через `existingClaim`. Для восстановления из копии используйте пустой claim и шаги 3–5. Откат на старую ревизию Helm без монтирования PVC снова запустит NATS с временным каталогом.

## Проверка хранения сообщений

Из корня OmnyDeploy выполните `bash verify/jetstream-render.sh` (Helm 3, yq v4, jq). В тестовом Kubernetes-контексте с классом хранения по умолчанию выполните `bash verify/jetstream-cluster.sh` (также kubectl, NATS CLI 0.2.4 и история Git). Скрипт создаёт отдельный namespace и удаляет его по завершении. Он проверяет перенос со старого чарта, пробное восстановление, права на том, замену pod, обновление релиза и сохранение PVC при удалении. Контрольный файловый stream содержит шесть сообщений. Позиция durable consumer и тело каждого следующего сообщения проверяются на разных этапах. Эти же команды выполняет workflow JetStream persistence.
