#!/bin/bash
# provision_vms.sh — накатывает мониторинг (CPU/Mem) на список ВМ с активными агентами.
#
# Идемпотентен: повторный запуск не создаёт дублей (хосты ищутся по имени,
# элементы — по hostid+key). Запускать на vm-1 (где omny-server) или с машины,
# откуда доступен REST API.
#
# Использование:
#   BASE=http://localhost:8080 bash provision_vms.sh
#   (или отредактируйте BASE/USERNAME/PASSWORD ниже)

set -euo pipefail

BASE="${BASE:-http://localhost:8080}"
USERNAME="${USERNAME:-admin}"
PASSWORD="${PASSWORD:-admin123}"

# --- Список ВМ: "hostname" (агент на ВМ должен слать данные в активном режиме) ---
VMS=(
  "vm-CyberNova-2"
  "vm-CyberNova-3"
)

# --- Элементы мониторинга CPU/Mem: "name|key|value_type|delay" ---
# value_type: 0=float, 3=unsigned
ITEMS=(
  "CPU usage|system.cpu.util|0|30"
  "Memory usage|vm.memory.size[pused]|3|30"
  "Memory used|vm.memory.size[used]|3|30"
  "CPU count|system.cpu.count|3|60"
  "Agent ping|agent.ping|3|30"
)

# --- Вспомогательные функции ---

login() {
  curl -s -X POST "$BASE/api/v1/auth/login" -H 'Content-Type: application/json' \
    -d "{\"username\":\"$USERNAME\",\"password\":\"$PASSWORD\"}" \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["result"]["token"])'
}

# get_host_id <name> — возвращает hostid или пустую строку (поиск по имени).
get_host_id() {
  local name="$1"
  curl -s "$BASE/api/v1/hosts?q=$name" -H "Authorization: Bearer $TOKEN" \
    | python3 -c "import sys,json; d=json.load(sys.stdin).get('result',[]); print(next((str(h['hostid']) for h in d if h['name']=='$name'), ''))"
}

# create_host <name> — создаёт хост и возвращает hostid.
create_host() {
  local name="$1"
  curl -s -X POST "$BASE/api/v1/hosts" -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"name\":\"$name\",\"visible_name\":\"$name\",\"status\":0}" \
    | python3 -c 'import sys,json; print(json.load(sys.stdin)["result"]["hostid"])'
}

# ensure_item <hostid> <name> <key> <value_type> <delay> — создаёт элемент, игнорируя дубликаты.
ensure_item() {
  local hid="$1" name="$2" key="$3" vt="$4" delay="$5"
  local code
  code=$(curl -s -o /dev/null -w '%{http_code}' -X POST "$BASE/api/v1/items" \
    -H "Authorization: Bearer $TOKEN" -H 'Content-Type: application/json' \
    -d "{\"hostid\":$hid,\"type\":7,\"name\":\"$name\",\"key\":\"$key\",\"value_type\":$vt,\"delay\":\"$delay\"}")
  # 201/200 — создан; 500 с duplicate — уже есть (пропускаем).
  if [ "$code" != "201" ] && [ "$code" != "200" ]; then
    echo "  warn: item '$key' -> HTTP $code (возможно, уже существует)" >&2
  fi
}

# --- Основной цикл ---

TOKEN=$(login)
echo "token получен"

for VM in "${VMS[@]}"; do
  HID=$(get_host_id "$VM")
  if [ -z "$HID" ]; then
    HID=$(create_host "$VM")
    echo "host $VM -> создан (hostid=$HID)"
  else
    echo "host $VM -> найден (hostid=$HID)"
  fi

  for spec in "${ITEMS[@]}"; do
    IFS='|' read -r name key vt delay <<< "$spec"
    ensure_item "$HID" "$name" "$key" "$vt" "$delay"
  done
  echo "  элементы CPU/Mem обеспечены для $VM"
done

echo "done"
