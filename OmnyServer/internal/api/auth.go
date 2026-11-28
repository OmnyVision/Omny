package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strings"
	"time"

	"omny.dev/pkg/api"
	"omny.dev/server/internal/auth"
	"omny.dev/server/internal/model"
)

// SetAuth подключает менеджер JWT и включает аутентификацию.
func (s *Server) SetAuth(m *auth.Manager) { s.auth = m }

func (s *Server) login(w http.ResponseWriter, r *http.Request) {
	if s.auth == nil || s.store == nil {
		writeError(w, http.StatusServiceUnavailable, api.NewError(api.CodeInternal, "auth not configured"))
		return
	}
	var body struct {
		Username string `json:"username"`
		Password string `json:"password"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil {
		writeError(w, http.StatusBadRequest, api.NewError(api.CodeInvalidRequest, err.Error()))
		return
	}

	user, err := s.store.GetUserByUsername(r.Context(), body.Username)
	if err != nil || !auth.CheckPassword(user.Password, body.Password) {
		writeError(w, http.StatusUnauthorized, api.NewError(api.CodeUnauthorized, "invalid credentials"))
		return
	}

	token, err := s.auth.Issue(user.UserID, user.Username, user.Role)
	if err != nil {
		writeError(w, http.StatusInternalServerError, api.NewError(api.CodeInternal, err.Error()))
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"result": map[string]any{"token": token, "role": user.Role}})
}

// optionalAuth allows anonymous bootstrap and verifies credentials when supplied.
func (s *Server) optionalAuth(next http.Handler) http.Handler {
	authenticated := s.authMiddleware(next)
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") == "" {
			next.ServeHTTP(w, r)
			return
		}
		authenticated.ServeHTTP(w, r)
	})
}

// authMiddleware проверяет JWT и кладёт claims в контекст.
func (s *Server) authMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if s.auth == nil {
			next.ServeHTTP(w, r)
			return
		}
		header := r.Header.Get("Authorization")
		token := strings.TrimPrefix(header, "Bearer ")
		if token == "" || token == header {
			writeError(w, http.StatusUnauthorized, api.NewError(api.CodeUnauthorized, "missing token"))
			return
		}
		claims, err := s.auth.Verify(token)
		if err != nil {
			writeError(w, http.StatusUnauthorized, api.NewError(api.CodeUnauthorized, "invalid token"))
			return
		}
		ctx := context.WithValue(r.Context(), claimsKey{}, claims)
		next.ServeHTTP(w, r.WithContext(ctx))
	})
}

// requireAdmin требует роль администратора для операций изменения.
func (s *Server) requireAdmin(next http.Handler) http.Handler {
	return s.requireRole(auth.RoleAdmin)(next)
}

// requireRole требует одну из перечисленных ролей (admin — всегда разрешён).
func (s *Server) requireRole(roles ...string) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if s.auth == nil {
				next.ServeHTTP(w, r)
				return
			}
			claims, _ := r.Context().Value(claimsKey{}).(*auth.Claims)
			if claims == nil || !auth.HasRole(claims.Role, roles...) {
				writeError(w, http.StatusForbidden, api.NewError(api.CodeForbidden, "insufficient role"))
				return
			}
			next.ServeHTTP(w, r)
		})
	}
}

type claimsKey struct{}

// currentUser возвращает аутентифицированного пользователя (или nil).
func currentUser(r *http.Request) *auth.Claims {
	claims, _ := r.Context().Value(claimsKey{}).(*auth.Claims)
	return claims
}

// audit записывает операцию изменения в журнал аудита.
func (s *Server) audit(r *http.Request, action, resourceType string, resourceID *uint64, details string) {
	if s.store == nil {
		return
	}
	var userID *uint64
	if c := currentUser(r); c != nil {
		userID = &c.UserID
	}
	_ = s.store.AddAuditLog(r.Context(), model.AuditLogEntry{
		UserID:       userID,
		Clock:        time.Now().Unix(),
		Action:       action,
		ResourceType: resourceType,
		ResourceID:   resourceID,
		Details:      details,
	})
}
