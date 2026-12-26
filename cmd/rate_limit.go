package cmd

import (
	"net"
	"net/http"
	"net/netip"
	"strconv"
	"time"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"
)

// Why the limits are what they are: docs/adr/0001-rate-limiting.md

// burstSeconds: one page asks for several things at once, so a short burst may use this many seconds' worth.
const burstSeconds = 6

// homesPerAddress: internet providers put several homes behind one address, so it gets more than one person.
const homesPerAddress = 3

type identify = func(c echo.Context) (string, error)

// limit lets each caller make `burst` requests at once, earned back evenly over `per`.
func limit(burst int, per time.Duration, who identify, message string) echo.MiddlewareFunc {
	wait := strconv.Itoa(max(1, int((per / time.Duration(burst)).Seconds())))
	return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
		Skipper: func(c echo.Context) bool { return c.Path() == "/health" }, // the host's own check
		// A caller is forgotten only after the whole allowance is back, else waiting would reset the limit early.
		Store: middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
			Rate: rate.Limit(float64(burst) / per.Seconds()), Burst: burst, ExpiresIn: max(per, 3*time.Minute),
		}),
		IdentifierExtractor: who,
		DenyHandler: func(c echo.Context, _ string, _ error) error {
			c.Response().Header().Set("Retry-After", wait)
			return c.JSON(http.StatusTooManyRequests, map[string]string{"error": message})
		},
	})
}

// LimitVisitors allows each internet address what homesPerAddress people may ask for, signed in or not.
func LimitVisitors(perSecond int) echo.MiddlewareFunc {
	return limit(homesPerAddress*perSecond*burstSeconds, burstSeconds*time.Second, visitor, "Too many requests. Wait a moment and try again.")
}

// LimitPeople does the same per signed-in person. Mount it after JWTMiddleware, one instance for all routes.
func LimitPeople(perSecond int) echo.MiddlewareFunc {
	return limit(perSecond*burstSeconds, burstSeconds*time.Second, person, "Too many requests. Wait a moment and try again.")
}

// LimitSignIns is for the only route that does work for people who are not signed in.
func LimitSignIns() echo.MiddlewareFunc {
	return limit(20, time.Minute, visitor, "Too many sign-in tries. Wait a minute.")
}

// PerMinute is for one costly action, or for several that share an instance.
func PerMinute(n int) echo.MiddlewareFunc {
	return limit(n, time.Minute, person, "Too many tries. Wait a minute.")
}

// PerHour is for actions that would tell a stranger something when repeated.
func PerHour(n int) echo.MiddlewareFunc {
	return limit(n, time.Hour, person, "Too many tries. Try again later.")
}

// person is who signed in, never the owner of a shared budget they work in.
func person(c echo.Context) (string, error) {
	if id, _ := c.Get("actor_id").(string); id != "" {
		return id, nil
	}
	return visitor(c)
}

// visitor is the caller's address as the web app's host passes it on. Anyone calling the API directly can
// make that header up, so it is never trusted for more than this. One home owns a whole IPv6 /64.
func visitor(c echo.Context) (string, error) {
	ip, err := netip.ParseAddr(c.RealIP())
	if err != nil {
		host, _, _ := net.SplitHostPort(c.Request().RemoteAddr)
		return host, nil
	}
	ip = ip.Unmap().WithZone("")
	if ip.Is6() {
		home, _ := ip.Prefix(64)
		return home.String(), nil
	}
	return ip.String(), nil
}
