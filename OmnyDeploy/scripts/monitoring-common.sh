# Общие параметры для provision_vms.sh и setup_lld.sh. Подключать через source.
BASE=${BASE:-http://localhost:8080}
USERNAME=${USERNAME:-admin}
: "${PASSWORD:?Задайте PASSWORD для доступа к API Omny}"
if (( $# == 0 )); then
  echo "Использование: bash $0 HOSTNAME [HOSTNAME ...]" >&2
  exit 2
fi
VMS=("$@")
for host in "${VMS[@]}"; do
  if [[ ! "$host" =~ ^[a-zA-Z0-9_][a-zA-Z0-9_.-]*$ ]]; then
    echo "Недопустимое имя хоста. Используйте буквы ASCII, цифры, дефис, точку и подчёркивание." >&2
    exit 2
  fi
done

# Пароль передаётся по stdin. curl и следующие команды его не наследуют.
export -n PASSWORD
login() {
  printf '%s' "$PASSWORD" |
    python3 -c 'import json,sys; print(json.dumps({"username":sys.argv[1],"password":sys.stdin.read()}))' "$USERNAME" |
    curl -fsS "$BASE/api/v1/auth/login" -H 'Content-Type: application/json' --data-binary @- |
    python3 -c 'import json,sys
token = json.load(sys.stdin)["result"]["token"]
if not isinstance(token, str) or not token or not token.isprintable():
    sys.exit("Некорректный токен API")
print(token)'
}

# curl читает заголовок из stdin, поэтому токен не попадает в аргументы процесса.
api() {
  printf 'Authorization: Bearer %s\n' "$TOKEN" | curl -H @- "$@"
}
