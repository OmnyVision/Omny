# Вход, пользователи и аудит

Все пути в этом разделе начинаются с `/api/v1`. В примерах списков показана максимум одна запись. Сервер может вернуть больше. Числовые ID взяты из тестовой базы. Используйте ID, полученные в своей сессии. [Авторизация, ошибки и типы полей](../docs_api.md)

## GET /auditlog

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/auditlog
```

Ответ — HTTP 200.

```json
{
  "result": [
    {
      "auditid": 69,
      "userid": 1,
      "clock": 1795840033,
      "action": "rollback",
      "resourcetype": "template_version",
      "details": "template 7 v1"
    }
  ]
}
```

## POST /auth/login

Передайте username и password. Сохраните result.token и передавайте его в Authorization: Bearer <JWT>. Неверная пара возвращает 401.

Доступ — без JWT.

```http
POST /api/v1/auth/login
Content-Type: application/json

{"username": "verify", "password": "example-password"}
```

Ответ — HTTP 200.

```json
{"result": {"role": "admin", "token": "<JWT>"}}
```

## GET /users

Возвращает список записей.

Доступ — любая роль с JWT.

```http
GET /api/v1/users
```

Ответ — HTTP 200.

```json
{"result": [{"userid": 1, "username": "verify", "role": "admin", "status": 0}]}
```

## POST /users

Поля тела запроса — [User](fields.md#user).

На пустой БД создаёт первого пользователя без токена. Затем нужен JWT администратора. username и password обязательны; пропущенная role получает значение user. Хеш пароля в ответе отсутствует.

Доступ — bootstrap или admin.

```http
POST /api/v1/users
Content-Type: application/json

{"username": "readerd537", "password": "example-password", "role": "read_only"}
```

Ответ — HTTP 201.

```json
{"result": {"userid": 3, "username": "readerd537", "role": "read_only", "status": 0}}
```
