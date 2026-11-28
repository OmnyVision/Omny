package api

type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ErrorResponse — стандартная обёртка ошибки: {"error":{"code","message"}}.
type ErrorResponse struct {
	Error Error `json:"error"`
}

const (
	CodeInvalidRequest = "invalid_request"
	CodeUnauthorized   = "unauthorized"
	CodeForbidden      = "forbidden"
	CodeNotFound       = "not_found"
	CodeConflict       = "conflict"
	CodeInternal       = "internal_error"
	CodeRateLimited    = "rate_limited"
)

// NewError создаёт ErrorResponse с указанными кодом и сообщением.
func NewError(code, message string) ErrorResponse {
	return ErrorResponse{Error: Error{Code: code, Message: message}}
}
