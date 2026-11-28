package omny

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
)

func TestTokenAndPagination(t *testing.T) {
	t.Setenv("OMNY_TOKEN", "env-token")
	file := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(file, []byte(" file-token\n"), 0600); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct{ file, want string }{{file, "file-token"}, {"", "env-token"}} {
		requests := 0
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Header.Get("Authorization") != "Bearer "+tc.want {
				t.Error("incorrect bearer")
			}
			offset, _ := strconv.Atoi(r.URL.Query().Get("offset"))
			if offset != requests*1000 {
				t.Error("bad offset")
			}
			requests++
			if offset == 0 {
				fmt.Fprint(w, `{"result":[`+strings.Repeat("{},", 999)+`{}]}`)
			} else {
				fmt.Fprint(w, `{"result":[{}]}`)
			}
		}))
		c, err := New(s.URL, tc.file)
		if err != nil {
			t.Fatal(err)
		}
		hosts, err := c.ListHosts(context.Background())
		s.Close()
		if err != nil || len(hosts) != 1001 || requests != 2 {
			t.Fatal(len(hosts), err)
		}
	}
	if err := os.WriteFile(file, nil, 0600); err != nil {
		t.Fatal(err)
	}
	for _, f := range []string{file, file + ".missing"} {
		if _, err := New("http://localhost", f); err == nil {
			t.Fatal("file must override env")
		}
	}
}
func TestSafeFailures(t *testing.T) {
	const secret = "test-secret"
	t.Setenv("OMNY_TOKEN", secret)
	other := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("redirect followed") }))
	defer other.Close()
	for _, status := range []int{302, 401, 403} {
		s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			w.Header().Set("Location", other.URL)
			w.WriteHeader(status)
			fmt.Fprint(w, secret)
		}))
		c, err := New(s.URL, "")
		if err != nil {
			t.Fatal(err)
		}
		_, err = c.CreateHost(context.Background(), Host{})
		s.Close()
		if err == nil || !strings.Contains(err.Error(), strconv.Itoa(status)) || strings.Contains(err.Error(), secret) {
			t.Fatal("unsafe or missing status")
		}
	}
}

func TestOpenInstallationAndLegacyImport(t *testing.T) {
	t.Setenv("OMNY_TOKEN", "")
	if err := os.Unsetenv("OMNY_TOKEN"); err != nil {
		t.Fatal(err)
	}
	s := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Authorization") != "" {
			t.Error("unexpected bearer")
		}
		if r.URL.Path == "/api/v1/history/import-info" {
			http.NotFound(w, r)
			return
		}
		if r.Method != "GET" {
			t.Error("unexpected write")
		}
		fmt.Fprint(w, `{"result":[]}`)
	}))
	defer s.Close()
	c, err := New(s.URL, "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = c.ListItems(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err = c.Destination(context.Background()); err == nil {
		t.Fatal("accepted legacy import")
	}
}
