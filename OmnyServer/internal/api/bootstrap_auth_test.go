package api

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"omny.dev/server/internal/auth"
)

func TestOptionalAuthForUserCreation(t *testing.T) {
	s := &Server{auth: auth.NewManager("bootstrap-test", time.Hour)}
	token, err := s.auth.Issue(7, "admin", auth.RoleAdmin)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		header string
		status int
		admin  bool
	}{
		{"", 204, false},
		{"Bearer " + token, 204, true},
		{"Bearer invalid", 401, false},
	} {
		req := httptest.NewRequest(http.MethodPost, "/api/v1/users", nil)
		req.Header.Set("Authorization", tc.header)
		rec := httptest.NewRecorder()
		s.optionalAuth(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			claims := currentUser(r)
			if (claims != nil) != tc.admin || (claims != nil && claims.Role != auth.RoleAdmin) {
				t.Fatal("unexpected identity for user creation")
			}
			w.WriteHeader(http.StatusNoContent)
		})).ServeHTTP(rec, req)
		if rec.Code != tc.status {
			t.Errorf("status %d, want %d", rec.Code, tc.status)
		}
	}
}
