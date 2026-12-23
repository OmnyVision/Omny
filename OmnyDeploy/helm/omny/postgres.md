# Основная PostgreSQL в Helm

При пустом `postgres.existingClaim` чарт создаёт PVC `<release>-postgres` с
`helm.sh/resource-policy: keep`, ReadWriteOnce и `postgres.storage` (по умолчанию 10Gi).
Строка с именем PVC в том же namespace подключает его без создания или изменения заявки,
даже при совпадении имён. Размер внешнего тома задаёт владелец. Service и порт 5432
остаются прежними. В обоих случаях одна реплика монтирует `data` в
`/var/lib/postgresql/data`. Смена имени ничего не копирует. Для PostgreSQL нужен отдельный PVC.
Чарт отклоняет совпадение с активным хранилищем NATS, журналом опросов
или БД OmnyLogs этого релиза. Другие релизы и внешних писателей проверяйте отдельно.

Recreate предусматривает перерыв при штатном обновлении Pod. ReadWriteOnce допускает
несколько Pod на одном узле. Второй релиз, ручное удаление Pod, другой контроллер
или потеря узла могут нарушить исключительность доступа. При неопределённом состоянии
узла остановите процедуру и подтвердите изоляцию прежнего писателя с администратором.
Не используйте принудительное удаление Pod, `--force` или автоматический rollback.

## Опись и окно обслуживания

Примеры рассчитаны на Bash, Helm 3, kubectl, jq и yq v4. Работайте из каталога
OmnyDeploy. Согласуйте окно, запретите параллельные обновления и автоматическое
масштабирование. Подготовьте защищённое хранилище вне репозитория. Все команды
ниже выполняйте по шагам и останавливайтесь при любой ошибке или расхождении.

<!-- inventory -->
```bash
set -euo pipefail
umask 077
ctx=lab-east
ns=monitoring
rel=omny
chart=./helm/omny
```

Следующий блок обязателен для всех способов восстановления, включая CSI.

<!-- inspect -->
```bash
db=$rel-postgres
dir=$(mktemp -d "$HOME/omny-recovery.XXXXXXXX")
k=(kubectl --context "$ctx" -n "$ns")
h=(helm --kube-context "$ctx" -n "$ns")
"${k[@]}" get namespace "$ns" -o custom-columns=NAME:.metadata.name,UID:.metadata.uid
"${h[@]}" history "$rel"
"${h[@]}" get values "$rel" -o yaml > "$dir/values.yaml"
"${h[@]}" get manifest "$rel" > "$dir/before.yaml"
"${k[@]}" get secret "$rel-secret" -o yaml > "$dir/secret.yaml"
yq '.postgres.existingClaim' "$dir/values.yaml"
"${k[@]}" get deploy "$db" -o json > "$dir/deployment.json"
data_claim() {
  jq -er '[.spec.template.spec.volumes[]|select(.name=="data").persistentVolumeClaim.claimName]
    | if length==1 and (.[0]|type=="string" and length>0) then .[0] else error("data") end' "$1"
}
db_image() {
  jq -er '[.spec.template.spec.containers[]|select(.name=="postgres").image]
    | if length==1 then .[0] else error("postgres") end' "$1"
}
binding() {
  local pvc volume
  pvc=$("${k[@]}" get pvc "$1" -o json)
  volume=$(jq -er 'select(.status.phase=="Bound" and .metadata.deletionTimestamp==null)
    | .spec.volumeName | select(length>0)' <<<"$pvc")
  "${k[@]}" get pv "$volume" -o json | jq -ec --argjson c "$pvc" '
    select(.status.phase=="Bound" and .metadata.deletionTimestamp==null and
      .spec.claimRef.uid==$c.metadata.uid and .spec.claimRef.name==$c.metadata.name and
      .spec.claimRef.namespace==$c.metadata.namespace) |
    {namespace:$c.metadata.namespace,claim:$c.metadata.name,uid:$c.metadata.uid,
     pv:.metadata.name,pvUID:.metadata.uid,claimRef:.spec.claimRef.uid}'
}
unused() {
  "${k[@]}" get pods -o json | jq -e --arg c "$1" '
    [.items[].spec.volumes[]? | select(.persistentVolumeClaim.claimName==$c)] | length==0'
}
claim=$(data_claim "$dir/deployment.json")
image=$(db_image "$dir/deployment.json")
binding "$claim" > "$dir/source.binding"
approved=$dir/source.binding
jq '.spec.template.spec.containers[]|select(.name=="postgres")|{image,volumeMounts}' "$dir/deployment.json"
"${k[@]}" get pvc "$claim" -o json > "$dir/source.json"
pv=$(jq -er 'select(.status.phase=="Bound" and .metadata.deletionTimestamp==null)|.spec.volumeName' "$dir/source.json")
source_uid=$(jq -er .metadata.uid "$dir/source.json")
"${k[@]}" get pv "$pv" -o json > "$dir/pv.json"
jq -e --arg uid "$source_uid" 'select(.spec.claimRef.uid==$uid) |
  {name:.metadata.name,uid:.metadata.uid,claim:.spec.claimRef.uid,class:.spec.storageClassName,
   access:.spec.accessModes,policy:.spec.persistentVolumeReclaimPolicy}' "$dir/pv.json"
sql() {
  "${k[@]}" exec -i "deploy/$1" -c postgres -- sh -ec '
    export PGPASSWORD="$POSTGRES_PASSWORD" PGCONNECT_TIMEOUT=5
    exec psql -X -h 127.0.0.1 -U "$POSTGRES_USER" -d "$POSTGRES_DB" -Atq -v ON_ERROR_STOP=1'
}
cat > "$dir/check.sql" <<'SQL'
SHOW data_directory;
SHOW server_version;
SELECT system_identifier FROM pg_control_system();
SELECT extname, extversion FROM pg_extension ORDER BY 1;
SELECT spcname, pg_tablespace_location(oid) FROM pg_tablespace ORDER BY 1;
SQL
sql "$db" < "$dir/check.sql" > "$dir/before.sql.out"
```

Сохраните версию чарта, digest образа, размеры, конфигурацию, исходные учётные
данные и внешние Secrets в защищённом архиве. Смена Secret сама по себе пароль
существующей БД не меняет. Сверьте фактический mount и каталог. Добавьте в
`check.sql` стабильные запросы по известным объектам, истории, квитанциям и правам
установки. После остановки всех клиентов, фоновых заданий и внешних писателей
повторите последний запрос. Готовность pg_isready не доказывает наличие данных.

Для полной установки согласуйте точку восстановления с OmnyLogs, очередями,
свидетельствами, правами и данными после копии. Следуйте правилам
[парного восстановления](https://github.com/OmnyVision/Omny/blob/main/OmnyDeploy/backup/README.md).
Скрипт Compose не копирует Kubernetes PVC. Восстановление только основной БД
может вернуть устаревшие права и потерять подтверждённые операции. Не открывайте
доступ до сверки и согласованной синхронизации.

## Остановка и холодная копия

Остановите клиентов также на уровне сети, чтобы Helm не возобновил запись
при запуске сервисов. Приостановите GitOps и HPA. Для копии и любой смены источника
выполните следующее.

<!-- stop -->
```bash
"${k[@]}" scale "deploy/$db" --replicas=0
"${k[@]}" rollout status "deploy/$db" --timeout=3m
"${k[@]}" wait --for=delete pod -l "app=$db" --timeout=3m
unused "$claim"
```

Дождитесь исчезновения всех Pod, включая Terminating, и подтверждения отсоединения
тома у драйвера. Выберите имя новой копии и выполните общий блок.
Следующие два способа взаимоисключающие. Не используйте имя старого тома.

<!-- target -->
```bash
target=omny-restored-01
```

<!-- helpers -->
```bash
test -n "$target" && test "$target" != "$claim" || exit 1
helper() {
  jq -n --arg claim "$1" --arg image "$image" --argjson ro "$2" '
   {apiVersion:"v1",kind:"Pod",metadata:{generateName:"pg-copy-"},
    spec:{restartPolicy:"Never",terminationGracePeriodSeconds:5,containers:[{name:"copy",image:$image,command:["sleep","3600"],
    volumeMounts:[{name:"disk",mountPath:"/disk",readOnly:$ro}]}],
    volumes:[{name:"disk",persistentVolumeClaim:{claimName:$claim}}]}}' |
    "${k[@]}" create -f - -o jsonpath='{.metadata.name}'
}
```

### Вариант 1. CSI

Нужны CRD VolumeSnapshot, VolumeSnapshotContent и VolumeSnapshotClass,
snapshot-controller и поддержка у драйвера. Создайте снимок остановленного
источника, проверьте его идентичность и status.readyToUse=true. Создайте
новую заявку с именем "$target" из этого VolumeSnapshot через dataSource.
Сохраните независимую копию вне исходного хранилища. Проверьте драйвер, класс,
топологию, размер и режим доступа. При WaitForFirstConsumer сначала подключите
том к служебному Pod только для чтения. Не запускайте PostgreSQL на пустом диске.

<!-- snapshot -->
```bash
unused "$target"
reader=$(helper "$target" true)
"${k[@]}" wait --for=condition=Ready "pod/$reader" --timeout=3m
"${k[@]}" exec "$reader" -- sh -ec 'test -s /disk/PG_VERSION && test ! -f /disk/postmaster.pid'
"${k[@]}" delete pod "$reader" --wait --timeout=3m
```

Перейдите непосредственно к общей проверке назначения.

### Вариант 2. Холодная файловая копия

Ниже альтернативная процедура для одного файлового тома без внешних tablespace,
WAL и символьных ссылок на другие диски. Нужны разрешение на служебный Pod,
tar с сохранением UID/GID и прав, совместимый образ и достаточное место.
Не архивируйте работающий каталог. Для нестандартных ACL, меток или шифрования
используйте средства драйвера. Проверьте владельца корневой директории и права
после распаковки. Не меняйте права на исходнике.

<!-- archive -->
```bash
reader=$(helper "$claim" true)
"${k[@]}" wait --for=condition=Ready "pod/$reader" --timeout=3m
"${k[@]}" exec "$reader" -- sh -ec 'cd /disk; test ! -f postmaster.pid; test -s PG_VERSION; tar cf - .' > "$dir/db.tar"
"${k[@]}" delete pod "$reader" --wait --timeout=3m
(cd "$dir" && shasum -a 256 db.tar > db.sha256 && tar tf db.tar > inventory.txt)
```

Перенесите архив, опись и контрольную сумму в независимое защищённое хранилище.
Проверьте восстановление из него. Проверьте совместимость топологии, класса,
размера и режима тома. При WaitForFirstConsumer привязка происходит после создания
служебного Pod. Создавайте только новую пустую заявку.

<!-- extract -->
```bash
(cd "$dir" && shasum -a 256 -c db.sha256)
jq --arg name "$target" '{apiVersion:"v1",kind:"PersistentVolumeClaim",metadata:{name:$name},
  spec:(.spec|{accessModes,storageClassName,resources,volumeMode})}' "$dir/source.json" |
  "${k[@]}" create -f -
writer=$(helper "$target" false)
"${k[@]}" wait --for=condition=Ready "pod/$writer" --timeout=3m
"${k[@]}" exec -i "$writer" -- sh -ec 'cd /disk; test -z "$(ls -A)"; tar xpf -; test -s PG_VERSION; ls -ldn .' < "$dir/db.tar"
"${k[@]}" delete pod "$writer" --wait --timeout=3m
```

### Общая проверка назначения для обоих вариантов

Сверьте полученную опись с данными хранилища перед пробным запуском.
Новая заявка и PV должны отличаться от исходных.

<!-- destination -->
```bash
unused "$target"
binding "$target" > "$dir/target.binding"
cat "$dir/target.binding"
target_uid=$(jq -er .uid "$dir/target.binding")
test "$(jq -er .pvUID "$dir/target.binding")" != "$(jq -er .pvUID "$dir/source.binding")"
test "$source_uid" != "$target_uid"
```

В изолированной сети запустите пробный релиз без прикладных сервисов. Убедитесь,
что имя свободно, образ, пароли и настройки совпадают, а PVC подключён только здесь.

<!-- trial -->
```bash
trial=pg-restore-check
"${h[@]}" install "$trial" "$chart" -f "$dir/values.yaml" \
  --set postgres.enabled=true,nats.enabled=false,server.enabled=false,frontend.enabled=false,logs.enabled=false \
  --set-string "postgres.image=$image,postgres.existingClaim=$target" --wait --timeout 5m
sql "$trial-postgres" < "$dir/check.sql" > "$dir/trial.out"
cmp "$dir/before.sql.out" "$dir/trial.out"
"${h[@]}" uninstall "$trial" --cascade foreground --wait --timeout 5m
unused "$target"
```

При любой ошибке оставьте клиентов выключенными. Сверьте журнал и идентичность
ресурсов перед повтором. Не перезаписывайте исходную БД.

## Сначала обновите прежний релиз на том же PVC

Даже если ранее в values было записано имя другого PVC, старый чарт мог его
игнорировать. Сверьте Deployment с сохранённым манифестом и вручную проверьте
все значения, включая образ и параметры остальных сервисов. Не используйте
`--reuse-values` вслепую. Пустая строка и отсутствие ключа включают управление
заявкой. Helm может удалить ключ при слиянии null. Для имён, включая числовые,
используйте `--set-string`.

Для прежней **управляемой** БД убедитесь, что исходный PVC действительно был в
манифесте Helm. Команды ниже предполагают, что он принадлежит этому релизу.

```bash
test "$claim" = "$db"
export db
yq -N 'select(.kind=="PersistentVolumeClaim" and .metadata.name==strenv(db)) | .metadata.name' "$dir/before.yaml" | grep -Fx "$db"
update=(upgrade "$rel" "$chart" -f "$dir/values.yaml" --set-string "postgres.image=$image" --set-string postgres.existingClaim=)
"${h[@]}" "${update[@]}" --dry-run=server >/dev/null
"${h[@]}" "${update[@]}" --wait --timeout 5m
"${h[@]}" history "$rel" -o json | jq -e '.[-1].status=="deployed"'
"${h[@]}" get manifest "$rel" | yq -N 'select(.kind=="PersistentVolumeClaim" and .metadata.name==strenv(db)) | .metadata.annotations."helm.sh/resource-policy"' - | grep -Fx keep
"${k[@]}" get pvc "$claim" -o json | jq -e --arg u "$source_uid" --arg pv "$pv" '
  .metadata.uid==$u and .metadata.deletionTimestamp==null and .status.phase=="Bound" and
  .spec.volumeName==$pv and .metadata.annotations["helm.sh/resource-policy"]=="keep"'
"${k[@]}" get pv "$pv" -o json | jq -e --slurpfile old "$dir/pv.json" '
  .metadata.uid==$old[0].metadata.uid and .spec.claimRef.uid==$old[0].spec.claimRef.uid'
"${k[@]}" get deploy "$db" -o json | jq -e '
  .spec.replicas==1 and .spec.strategy=={"type":"Recreate"}'
sql "$db" < "$dir/check.sql" > "$dir/current.out"
cmp "$dir/before.sql.out" "$dir/current.out"
```

Если ревизия неуспешна, операция продолжается или проверки расходятся,
**не удаляйте релиз**. Исправление аннотации вручную не меняет сохранённый
манифест Helm. Не откатывайтесь к ревизии без keep. При обычном upgrade
на том же PVC ручная остановка нужна только для холодной копии. Для уже
внешнего PVC сохраняйте точное имя, проверяйте отсутствие этой заявки в
манифесте и неизменность владельца вместо проверки keep.

## Смена источника и возврат

Повторите остановку и проверку отсутствия потребителей на обоих PVC.
При изменении данных после пробы подготовьте новую согласованную копию.
Сверьте с описью UID назначения, его PV, режим, владельца, версию PostgreSQL
и расширений, каталог и права. Не вычисляйте подтверждение заново по одному имени.

<!-- switch -->
```bash
unused "$claim"
unused "$target"
binding "$target" | cmp "$dir/target.binding" -
"${k[@]}" get pvc "$target" -o json | jq -e --arg id "$target_uid" '
 .metadata.uid==$id and .metadata.deletionTimestamp==null and .status.phase=="Bound"'
switch=(upgrade "$rel" "$chart" -f "$dir/values.yaml" --set-string "postgres.image=$image"
  --set-string "postgres.existingClaim=$target,postgres.confirmClaimUID=$target_uid")
"${h[@]}" "${switch[@]}" --dry-run=server >/dev/null
"${h[@]}" "${switch[@]}" --wait --timeout 5m
"${k[@]}" rollout status "deployment/$db" --timeout=3m
"${k[@]}" get deploy "$db" -o json | jq -e --arg c "$target" '
  [.spec.template.spec.volumes[]|select(.name=="data").persistentVolumeClaim.claimName]==[$c]'
"${k[@]}" get pvc "$target" -o json | jq -e --arg id "$target_uid" '.metadata.uid==$id'
sql "$db" < "$dir/check.sql" > "$dir/switched.out"
cmp "$dir/before.sql.out" "$dir/switched.out"
binding "$target" | cmp "$dir/target.binding" -
approved=$dir/target.binding
"${k[@]}" get events --sort-by=.metadata.creationTimestamp
```

Верните клиентов только после проверки данных и зависимых систем. В следующей
конфигурации оставьте точное имя и очистите одноразовое подтверждение.
Для отключения БД также требуется полная остановка. После отключения
Deployment отсутствует. Для повторного включения задайте enabled=true в
секции postgres и confirmClaimUID из подтверждённой описи активного PVC.
Пример для подключения внешнего тома после отключения. Файл values должен
содержать проверенные параметры и прежние секреты. Передайте путь к сохранённой
подтверждённой описи в approved. Не выполняйте этот блок при обычной смене источника.

```bash
resume_claim=$(jq -er .claim "$approved")
resume_uid=$(jq -er .uid "$approved")
binding "$resume_claim" | cmp "$approved" -
unused "$resume_claim"
"${h[@]}" upgrade "$rel" "$chart" -f "$dir/values.yaml" \
  --set postgres.enabled=true,postgres.createNewClaim=false \
  --set-string "postgres.existingClaim=$resume_claim,postgres.confirmClaimUID=$resume_uid" \
  --wait --timeout 5m
binding "$resume_claim" | cmp "$approved" -
```

Сверьте SQL с актуальной контрольной выборкой до открытия доступа.
Для внешнего источника явно укажите его имя. Для управляемого оставьте
existingClaim пустым. Старый сохранённый том может содержать устаревшие данные.
Если в существующем релизе БД создаётся впервые и управляемой заявки нет,
явно разрешите создание пустой БД через postgres.createNewClaim=true без UID.
Для восстановления этот параметр запрещён. После первого запуска верните
его в false. При чистом install этого параметра не требуется.

Для возврата после неудачи
изолируйте клиентов, сохраните новые записи отдельно и согласуйте их перенос.
Проверьте фактически смонтированный том и исключите второго писателя. С исправленным
чартом повторите процедуру переключения на проверенный прежний PVC с его прежним UID.
При возврате в управляемый режим задайте пустое имя только для подтверждённого
стандартного PVC этого релиза. Не создавайте пустой том для обхода отказа.

### Предварительная проверка обновления

В Helm 3.17.3 команды `helm upgrade --dry-run` и `helm upgrade --dry-run=client`
показывают будущие манифесты. Helm читает историю релиза, но шаблон не получает
живые объекты через `lookup`. Успешный просмотр не подтверждает наличие,
привязку или свободу PVC. Не включайте `postgres.createNewClaim` ради просмотра.

Для проверки состояния кластера используйте `--dry-run=server` с теми же
параметрами, что и при реальном обновлении. Пример для неизменных настроек
уже обновлённого релиза приведён ниже. Для перехода используйте команды из
соответствующего раздела с явно проверенными значениями.

```bash
"${h[@]}" upgrade "$rel" "$chart" --dry-run=server --hide-secret >/dev/null
```

Помимо обычных прав Helm нужны get Deployment и PVC в namespace, при переходе
также list Pod. При неполном ответе API возможна дополнительная проверка Secret
релиза. Пустой список Pod допустим. Отказ в доступе требует проверки прав.
Сверяйте сохранённый манифест, особенно после ручного удаления ресурсов или
изменения метаданных. `lookup` не блокирует гонки и не проверяет содержимое.
При первой установке, `helm template` (включая `--is-upgrade`), rollback и
uninstall не полагайтесь на проверки перехода. Для GitOps выполняйте их
отдельно до применения.

## Переустановка и аварии

Выберите один сценарий. При переустановке без переноса используйте исходную
подтверждённую опись source.binding. После успешного переключения на B используйте
только target.binding, выбранную блоком переключения. Переменные claim, source_uid,
pv и исходный каталог с values хранятся для явного возврата на A. Если оболочка
закрывалась, восстановите контекст, функции и путь approved к ранее утверждённой
описи. Не выбирайте PVC по наличию keep или по имени релиза.

Остановите клиентов, оставив PostgreSQL доступной для контрольных запросов.
Проверьте независимую копию и актуальность сверочных запросов, включая последние
записи после перехода. Отключите автоматические контроллеры. Для полной установки
согласуйте действия с остальными сервисами. Оставьте namespace и PVC.

<!-- active -->
```bash
active=$(mktemp -d "$HOME/omny-active.XXXXXXXX")
deployed_revision() {
  "${h[@]}" history "$rel" -o json | jq -er '.[-1]|select(.status=="deployed")|.revision'
}
active_revision=$(deployed_revision)
printf '%s\n' "$active_revision" > "$active/revision"
"${k[@]}" get deploy "$db" -o json > "$active/deployment.json"
active_claim=$(data_claim "$active/deployment.json")
active_image=$(db_image "$active/deployment.json")
binding "$active_claim" > "$active/binding"
if ! cmp -s "$approved" "$active/binding"; then
  echo 'Active PVC differs from approved inventory' >&2
  exit 1
fi
"${h[@]}" get values "$rel" -o yaml > "$active/values.yaml"
"${h[@]}" get manifest "$rel" > "$active/manifest.yaml"
export active_claim db
yq -N 'select(.kind=="Deployment" and .metadata.name==strenv(db)) |
  .spec.template.spec.volumes[] | select(.name=="data") | .persistentVolumeClaim.claimName' \
  "$active/manifest.yaml" | grep -Fx "$active_claim"
yq -N 'select(.kind=="PersistentVolumeClaim") | .metadata.name' "$active/manifest.yaml" > "$active/claims"
if grep -Fx "$active_claim" "$active/claims"; then
  yq -N 'select(.kind=="PersistentVolumeClaim" and .metadata.name==strenv(active_claim)) |
    .metadata.annotations."helm.sh/resource-policy"' "$active/manifest.yaml" | grep -Fx keep
  "${k[@]}" get pvc "$active_claim" -o json | jq -e '.metadata.annotations["helm.sh/resource-policy"]=="keep"'
fi
cp "$dir/check.sql" "$active/check.sql"
sql "$db" < "$active/check.sql" > "$active/current.out"
```

Сверьте актуальные секреты и образ с активной установкой. При любом расхождении
остановитесь. Убедитесь, что ревизия не менялась. После остановки дождитесь
освобождения тома у драйвера.

<!-- offline -->
```bash
"${k[@]}" scale "deploy/$db" --replicas=0
"${k[@]}" rollout status "deploy/$db" --timeout=3m
"${k[@]}" wait --for=delete pod -l "app=$db" --timeout=3m
unused "$active_claim"
```

<!-- reinstall -->
```bash
"${k[@]}" get deploy "$db" -o json > "$active/stopped.json"
test "$(deployed_revision)" = "$active_revision"
jq -e --slurpfile live "$active/deployment.json" '
  .metadata.uid==$live[0].metadata.uid and .spec.replicas==0 and
  (.status.replicas // 0)==0 and .status.observedGeneration==.metadata.generation' "$active/stopped.json"
test "$(data_claim "$active/stopped.json")" = "$active_claim"
test "$(db_image "$active/stopped.json")" = "$active_image"
unused "$active_claim"
binding "$active_claim" | cmp "$active/binding" -
"${h[@]}" uninstall "$rel" --cascade foreground --wait --timeout 5m
unused "$active_claim"
binding "$active_claim" | cmp "$active/binding" -
"${h[@]}" install "$rel" "$chart" -f "$active/values.yaml" \
  --set-string "postgres.image=$active_image,postgres.existingClaim=$active_claim" \
  --set-string postgres.confirmClaimUID= --set postgres.createNewClaim=false --wait --timeout 5m
"${k[@]}" get deploy "$db" -o json > "$active/installed.json"
test "$(data_claim "$active/installed.json")" = "$active_claim"
binding "$active_claim" | cmp "$active/binding" -
sql "$db" < "$active/check.sql" > "$active/reattached.out"
cmp "$active/current.out" "$active/reattached.out"
```

Убедитесь, что основной PVC отсутствует в новом манифесте.

При Pending проверьте имя, namespace, StorageClass, квоты и события PVC.
При FailedMount, Multi-Attach или таймауте проверьте Pod, привязку PV, узел
и завершение отсоединения. При неожиданно пустой БД немедленно закройте запись,
сверьте идентификатор кластера, mount, каталог и старую опись. Не запускайте
повторную инициализацию. keep не защищает от удаления namespace, явного удаления
PVC или внешнего контроллера. Если PVC потерян, при Retain администратор
может повторно привязать известный освобождённый PV после сверки диска.
Не очищайте claimRef автоматически. У новой заявки будет новый UID.
При утрате диска восстановите проверенную копию на отдельном томе.

## Необратимое удаление одной заявки

Только по отдельному подтверждению владельца после проверки независимой копии
пробным восстановлением. Остановите клиентов, удалите потребителей, исключите
повторный запуск и сверьте контекст, namespace, имя, UID и политику с описью.
Ни установка, ни возврат, ни обычное удаление релиза этого шага не требуют.

```bash
printf '%s %s %s %s %s\n' "$ctx" "$ns" "$claim" "$source_uid" "$pv"
unused "$claim"
"${k[@]}" get pvc "$claim" -o json | jq -e --arg uid "$source_uid" --arg pv "$pv" '
  .metadata.uid==$uid and .spec.volumeName==$pv'
"${k[@]}" get pv "$pv" -o json | jq -er --slurpfile old "$dir/pv.json" '
  select(.metadata.uid==$old[0].metadata.uid and .spec.claimRef.uid==$old[0].spec.claimRef.uid
    and .spec.persistentVolumeReclaimPolicy==$old[0].spec.persistentVolumeReclaimPolicy)
  | .spec.persistentVolumeReclaimPolicy'
read -r -p 'Введите подтверждённый UID удаляемого PVC: ' approved
test "$approved" = "$source_uid"
"${k[@]}" delete pvc "$claim"
```

При Delete драйвер может удалить сам диск. Проверьте результат у провайдера.
При Retain передайте освобождённый PV администратору для отдельного решения
о хранении или уничтожении.
