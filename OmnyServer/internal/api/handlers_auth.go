package api

import (
	"encoding/json"
	"errors"
	"net/http"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/model"
	"omny.dev/server/internal/store"
)

// listUsers возвращает всех пользователей (без хешей паролей).
func (s *Server) listUsers(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	users, err := s.store.ListUsers(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": users})
}

// createUser создаёт пользователя. Анонимный запрос выполняет bootstrap: атомарно
// создаёт первого пользователя, если пользователей ещё нет. После bootstrap создание
// пользователей доступно только роли admin.
func (s *Server) createUser(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}

	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
		Role     string `json:"role"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}
	if body.Username == "" || body.Password == "" {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, "username and password required"))
		return
	}
	if body.Role == "" {
		body.Role = auth.RoleUser
	}

	hash, err := auth.HashPassword(body.Password)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	user := model.User{Username: body.Username, Password: hash, Role: body.Role, Status: 0}

	claims := currentUser(r)
	var created model.User
	if claims == nil {
		// Bootstrap: атомарно создаём первого пользователя.
		created, err = s.store.CreateFirstUser(r.Context(), user)
		if errors.Is(err, store.ErrUsersExist) {
			writeError(w, http.StatusForbidden, api.NewError(api.CodeForbidden, "bootstrap уже выполнен, требуется admin"))
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
			return
		}
	} else {
		if claims.Role != auth.RoleAdmin {
			writeError(w, http.StatusForbidden, api.NewError(api.CodeForbidden, "admin role required"))
			return
		}
		created, err = s.store.CreateUser(r.Context(), user)
		if err != nil {
			writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
			return
		}
	}

	created.Password = ""
	s.audit(r, "create", "user", &created.UserID, created.Username)
	writeJSON(w, http.StatusCreated, map[string]any{"result": created})
}

func (s *Server) listAuditLog(w http.ResponseWriter, r *http.Request) {
	if !s.requireStore(w) {
		return
	}
	entries, err := s.store.ListAuditLog(r.Context())
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": entries})
}
