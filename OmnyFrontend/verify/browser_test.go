package verify

import (
	"bytes"
	_ "embed"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"net/http/httputil"
	"net/url"
	"os"
	"strings"
	"testing"
	"time"
)

// Отправка команды ChromeDriver и проверка ответа WebDriver.
func command(t *testing.T, method, endpoint string, payload any) json.RawMessage {
	t.Helper()
	body, err := json.Marshal(payload)
	if err != nil {
		t.Fatal(err)
	}
	req, err := http.NewRequest(method, endpoint, bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	client := &http.Client{Timeout: 20 * time.Second}
	resp, err := client.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	var reply struct{ Value json.RawMessage }
	if err := json.NewDecoder(resp.Body).Decode(&reply); err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("%s %s: HTTP %d: %s", method, endpoint, resp.StatusCode, reply.Value)
	}
	return reply.Value
}

// Ожидание видимого элемента после перехода или смены языка.
func waitFor(t *testing.T, session, condition string) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for time.Now().Before(deadline) {
		result := command(t, "POST", session+"/execute/sync", map[string]any{"script": condition, "args": []string{}})
		if string(result) == "true" {
			return
		}
		time.Sleep(100 * time.Millisecond)
	}
	t.Fatalf("страница не перешла в ожидаемое состояние: %s", condition)
}

func openBrowser(t *testing.T) (string, string) {
	t.Helper()
	target, err := url.ParseRequestURI(os.Getenv("FRONTEND_URL"))
	if err != nil || target.Host == "" {
		t.Fatal("задайте FRONTEND_URL с адресом контейнера фронтенда")
	}
	mux := http.NewServeMux()
	mux.HandleFunc("/api/v1/timeperiods", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		io.WriteString(w, `{"result":[]}`)
	})
	mux.Handle("/", httputil.NewSingleHostReverseProxy(target))
	frontend := httptest.NewServer(mux)
	t.Cleanup(frontend.Close)

	driver := strings.TrimRight(os.Getenv("WEBDRIVER_URL"), "/")
	if driver == "" {
		driver = "http://127.0.0.1:9515"
	}
	capabilities := map[string]any{"browserName": "chrome", "goog:chromeOptions": map[string]any{
		"args": []string{"--headless=new", "--disable-dev-shm-usage"},
	}}
	reply := command(t, "POST", driver+"/session", map[string]any{"capabilities": map[string]any{"alwaysMatch": capabilities}})
	var browser struct{ SessionID string }
	if err := json.Unmarshal(reply, &browser); err != nil || browser.SessionID == "" {
		t.Fatalf("ChromeDriver не вернул идентификатор сессии: %s", reply)
	}
	session := driver + "/session/" + browser.SessionID
	t.Cleanup(func() { command(t, "DELETE", session, map[string]string{}) })
	command(t, "POST", session+"/url", map[string]string{"url": frontend.URL + "/login"})
	return session, frontend.URL
}

// Проверка формы входа и сохранения языка в собранном фронтенде.
func TestFrontendLanguage(t *testing.T) {
	session, origin := openBrowser(t)
	waitFor(t, session, `return [...document.querySelectorAll('button')].some(b => b.offsetWidth && b.textContent.trim() === 'Войти')`)
	command(t, "POST", session+"/execute/sync", map[string]any{"script": "localStorage.setItem('omny-token','frontend-smoke')", "args": []string{}})
	command(t, "POST", session+"/url", map[string]string{"url": origin + "/time-periods"})
	waitFor(t, session, `return document.querySelector('h1')?.innerText === 'Периоды времени'`)
	command(t, "POST", session+"/execute/sync", map[string]any{"script": `
		const select = document.querySelector('select[aria-label="Язык"]')
		select.value = 'en'
		select.dispatchEvent(new Event('change', {bubbles: true}))
	`, "args": []string{}})
	waitFor(t, session, `return document.querySelector('h1')?.innerText === 'Time periods'`)
	command(t, "POST", session+"/refresh", map[string]string{})
	waitFor(t, session, `return document.querySelector('select[aria-label="Language"]')?.value === 'en'`)
}

//go:embed host-detail.js
var hostDetailScenario string

func TestHostDetailLatestSelection(t *testing.T) {
	session, _ := openBrowser(t)
	command(t, "POST", session+"/execute/sync", map[string]any{"script": "localStorage.setItem('omny-lang','en')", "args": []string{}})
	command(t, "POST", session+"/refresh", map[string]string{})
	waitFor(t, session, "return !!document.querySelector('form button')")
	reply := command(t, "POST", session+"/execute/async", map[string]any{"script": hostDetailScenario + "\nconst done=arguments[0];verifyHostDetail().then(()=>done('ok'),e=>done(String(e)))", "args": []string{}})
	if string(reply) != `"ok"` {
		t.Fatal(string(reply))
	}
}
