package cmd

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/labstack/echo/v4"
)

// limited serves one route behind mw; X-Test-Actor and X-Test-Owner stand in for JWTMiddleware.
func limited(path string, mw echo.MiddlewareFunc) func(headers ...string) *httptest.ResponseRecorder {
	e := echo.New()
	signIn := func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			c.Set("actor_id", c.Request().Header.Get("X-Test-Actor"))
			c.Set("user_id", c.Request().Header.Get("X-Test-Owner"))
			return next(c)
		}
	}
	e.GET(path, func(c echo.Context) error { return c.NoContent(http.StatusOK) }, signIn, mw)
	return func(headers ...string) *httptest.ResponseRecorder {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		for i := 0; i < len(headers); i += 2 {
			req.Header.Set(headers[i], headers[i+1])
		}
		rec := httptest.NewRecorder()
		e.ServeHTTP(rec, req)
		return rec
	}
}

func wantCode(t *testing.T, what string, rec *httptest.ResponseRecorder, code int) {
	t.Helper()
	if rec.Code != code {
		t.Fatalf("%s: got %d, want %d", what, rec.Code, code)
	}
}

func TestPeopleAreLimitedSeparately(t *testing.T) {
	call := limited("/x", PerMinute(2))
	for range 2 {
		wantCode(t, "within the limit", call("X-Test-Actor", "a", "X-Test-Owner", "owner"), 200)
	}
	rec := call("X-Test-Actor", "a", "X-Test-Owner", "owner", "X-Forwarded-For", "9.9.9.9")
	wantCode(t, "over the limit, also from another address", rec, 429)
	if got := rec.Header().Get("Retry-After"); got != "30" {
		t.Fatalf("Retry-After %q, want 30", got)
	}
	wantCode(t, "someone else in the same shared budget", call("X-Test-Actor", "b", "X-Test-Owner", "owner"), 200)
}

func TestVisitorsAreLimitedByAddress(t *testing.T) {
	const from = "X-Forwarded-For"
	call := limited("/x", LimitVisitors(1))
	for range homesPerAddress * burstSeconds {
		wantCode(t, "a page's burst", call(from, "1.2.3.4"), 200)
	}
	wantCode(t, "over the limit, behind proxies", call(from, "1.2.3.4, 10.0.0.1"), 429)
	wantCode(t, "another address", call(from, "1.2.3.5"), 200)

	call = limited("/x", limit(1, time.Minute, visitor, ""))
	wantCode(t, "IPv6", call(from, "2001:db8:1:2::1"), 200)
	wantCode(t, "the same home on IPv6", call(from, "2001:db8:1:2:ffff::9"), 429)
	wantCode(t, "a made-up address", call(from, "nonsense"), 200)
	wantCode(t, "another made-up address is the same caller", call(from, "more nonsense"), 429)
}

func TestAllowanceComesBack(t *testing.T) {
	call := limited("/x", limit(1, 50*time.Millisecond, visitor, ""))
	wantCode(t, "first", call(), 200)
	wantCode(t, "second", call(), 429)
	time.Sleep(80 * time.Millisecond)
	wantCode(t, "after waiting", call(), 200)
}

func TestHealthIsNeverLimited(t *testing.T) {
	call := limited("/health", LimitVisitors(1))
	for range 50 {
		wantCode(t, "health", call(), 200)
	}
}
