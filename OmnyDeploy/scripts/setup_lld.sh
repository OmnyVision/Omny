#!/bin/bash
# setup_lld.sh — настраивает low-level discovery (файловые системы) на список ВМ.
#
# Для каждой ВМ:
#   1. создаёт discovery-элемент vfs.fs.discovery (активный, type=7);
#   2. создаёт LLD-правило "Filesystems" с ключом vfs.fs.discovery;
#   3. создаёт прототип элемента vfs.fs.size[{#FSNAME},pfree].
#
# Идемпотентен: повторный запуск не создаёт дублей (по hostid+key / name).
# Запускать на vm-1 или с машины, откуда доступен REST API.

set -euo pipefail

BASE="${BASE:-http://localhost:8080}"
USERNAME="${USERNAME:-admin}"
PASSWORD="${PASSWORD:-admin123}"

# Список ВМ (hostname).
VMS=(
  "vm-CyberNova-2"
  "vm-CyberNova-3"
)

login() {
  curl -s -X POST "$BASE/api/v1/auth/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$USERNAME\",\"password\":\"$PASSWORD\"}" \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["result"]["token"])'
}

get_host_id() {
  local name="$1"
  curl -s "$BASE/api/v1/hosts?q=$name" -H "Authorization: Bearer $TOKEN" \
    | python3 -c "import sys,json; d=json.load(sys.stdin).get('result',[]); print(next((str(h['hostid']) for h in d if h['name']=='$name'), ''))"
}

# ensure_item <hostid> <name> <key> <value_type> <delay>
ensure_item() {
  local hid="$1" name="$2" key="$3" vt="$4" delay="$5"
  curl -s -o /dev/null -X POST "$BASE/api/v1/items" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"hostid\":$hid,\"type\":7,\"name\":\"$name\",\"key\":\"$key\",\"value_type\":$vt,\"delay\":\"$delay\"}"
}

# get_lld_rule_id <hostid> <name> — возвращает lld_ruleid или пустую строку.
get_lld_rule_id() {
  local hid="$1" name="$2"
  curl -s "$BASE/api/v1/lld/rules" -H "Authorization: Bearer $TOKEN" \
    | python3 -c "import sys,json; d=json.load(sys.stdin).get('result') or []; print(next((str(r['lld_ruleid']) for r in d if r['hostid']==$hid and r['name']=='$name'), ''))"
}

TOKEN=$(login)

for VM in "${VMS[@]}"; do
  HID=$(get_host_id "$VM")
  if [ -z "$HID" ]; then
    echo "host $VM не найден — пропускаю" >&2
    continue
  fi

  # 1. Discovery-элемент.
  ensure_item "$HID" "Filesystem discovery" "vfs.fs.discovery" 1 "60"

  # 2. LLD-правило.
  RID=$(get_lld_rule_id "$HID" "Filesystems")
  if [ -z "$RID" ]; then
    RID=$(curl -s -X POST "$BASE/api/v1/lld/rules" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
      -d "{\"hostid\":$HID,\"name\":\"Filesystems\",\"key\":\"vfs.fs.discovery\",\"type\":0,\"delay\":\"1h\",\"status\":0,\"grace_period\":1800}" \
      | python3 -c 'import sys,json; print(json.load(sys.stdin)["result"]["lld_ruleid"])')
    echo "  LLD rule Filesystems -> $RID"
  else
    echo "  LLD rule Filesystems -> $RID (найдено)"
  fi

  # 3. Прототип элемента (type=7 — активный, чтобы агент слал данные).
  curl -s -o /dev/null -X POST "$BASE/api/v1/lld/rules/$RID/item-prototypes" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d '{"name":"Free space on {#FSNAME}","key":"vfs.fs.size[{#FSNAME},pfree]","type":7,"value_type":3,"delay":"60"}'

  echo "  LLD настроен для $VM (hostid=$HID, rule=$RID)"
done

echo "done"
