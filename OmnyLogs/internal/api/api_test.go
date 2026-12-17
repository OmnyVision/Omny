package api

import (
	"context"
	"errors"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/golang-jwt/jwt/v5"
)

func TestLogsHTTPAutonomy(t *testing.T) {
	token := func(alg jwt.SigningMethod, key string, expires int64) string {
		claims := jwt.MapClaims{}
		if expires != 0 {
			claims["exp"] = expires
		}
		signed, err := jwt.NewWithClaims(alg, claims).SignedString([]byte(key))
		if err != nil {
			t.Fatal(err)
		}
		return signed
	}
	future := time.Now().Add(time.Hour).Unix()
	valid := token(jwt.SigningMethodHS256, "key", future)
	for _, tc := range []struct {
		jwt, host string
		code      int
	}{
		{"", "1", 401}, {token(jwt.SigningMethodHS256, "key", 0), "1", 401},
		{token(jwt.SigningMethodHS256, "key", 1), "1", 401},
		{token(jwt.SigningMethodHS256, "other", future), "1", 401},
		{token(jwt.SigningMethodHS384, "key", future), "1", 401},
		{valid, "0", 400}, {valid, "9223372036854775808", 400}, {valid, "1", 503}, {valid, "2", 200},
	} {
		calls := 0
		handler := Handler(nil, "key", time.Second, func(_ context.Context, id uint64) (bool, error) {
			calls++
			if id == 2 {
				return false, nil
			}
			return false, errors.New("unconfirmed")
		})
		req := httptest.NewRequest("GET", "/api/v1/logs?hostid="+tc.host, nil)
		req.Header.Set("Authorization", "Bearer "+tc.jwt)
		w := httptest.NewRecorder()
		handler.ServeHTTP(w, req)
		if w.Code != tc.code || (tc.code == 401 || tc.code == 400) && calls != 0 || tc.code == 503 && strings.Contains(w.Body.String(), "total") {
			t.Fatalf("host %s status %d calls %d", tc.host, w.Code, calls)
		}
	}
}
