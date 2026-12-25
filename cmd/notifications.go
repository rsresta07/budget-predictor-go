package cmd

import (
	"context"
	"log"
	"net/http"
	"slices"
	"strings"
	"time"

	"budget-predictor/db"
	"budget-predictor/notify"

	"github.com/labstack/echo/v4"
	"github.com/labstack/echo/v4/middleware"
	"golang.org/x/time/rate"
)

// notifier is nil while the FIREBASE_* settings are missing. Then nothing is queued or sent, and
// /notifications/push/config tells the web app to hide everything about notifications.
var (
	notifier  *notify.Service
	notifyWeb notify.WebConfig
)

const maxTokenLength = 4096

// StartNotifications connects to Firebase and starts the reminders. A wrong setting turns notifications
// off with a line in the log; it never stops the API.
func StartNotifications(ctx context.Context) {
	cfg, ok, err := notify.ConfigFromEnv()
	if err != nil {
		log.Printf("notifications are off: %v", err)
		return
	}
	if !ok {
		log.Println("notifications are off: no FIREBASE_* settings")
		return
	}
	sender, err := notify.NewSender(ctx, cfg)
	if err != nil {
		log.Printf("notifications are off: %v", err)
		return
	}
	notifier, notifyWeb = notify.NewService(notify.NewRepository(db.DB), sender, notifyRules()...), cfg.Web
	notifier.Start(ctx)
	log.Println("notifications are on")
}

// RegisterNotifications mounts the routes. They always act on the signed-in person, also in a shared budget.
func RegisterNotifications(g *echo.Group) {
	perUser := func(perMinute int) echo.MiddlewareFunc {
		return middleware.RateLimiterWithConfig(middleware.RateLimiterConfig{
			Store: middleware.NewRateLimiterMemoryStoreWithConfig(middleware.RateLimiterMemoryStoreConfig{
				Rate: rate.Limit(float64(perMinute) / 60), Burst: perMinute, ExpiresIn: 3 * time.Minute,
			}),
			IdentifierExtractor: func(c echo.Context) (string, error) { id, _ := c.Get("user_id").(string); return id, nil },
			DenyHandler: func(c echo.Context, _ string, _ error) error {
				return c.JSON(http.StatusTooManyRequests, map[string]string{"error": "Too many tries. Wait a minute."})
			},
		})
	}
	g.GET("/push/config", PushConfigHandler)
	on := g.Group("", requireNotifier)
	on.GET("/push/status", PushStatusHandler)
	on.POST("/push/subscribe", SubscribePushHandler, perUser(30))
	on.POST("/push/unsubscribe", UnsubscribePushHandler, perUser(30))
	on.POST("/push/test", TestPushHandler, perUser(5))
	on.GET("", ListNotificationsHandler)
	on.GET("/unread-count", UnreadNotificationsHandler)
	on.POST("/read-all", ReadNotificationsHandler)
	on.POST("/:id/read", ReadNotificationsHandler)
	on.GET("/preferences", GetNotificationPrefsHandler)
	on.PUT("/preferences", SetNotificationPrefHandler)
}

func requireNotifier(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		if notifier == nil {
			return c.JSON(http.StatusServiceUnavailable, map[string]string{"error": "Notifications are not set up on the server."})
		}
		return next(c)
	}
}

func PushConfigHandler(c echo.Context) error {
	return c.JSON(http.StatusOK, map[string]any{"enabled": notifier != nil, "config": notifyWeb})
}

func PushStatusHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	tokens, err := notifier.Repo.Tokens(c.Request().Context(), []string{userID})
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]any{"enabled": true, "devices": len(tokens[userID])})
}

type pushDevice struct {
	Token      string `json:"token"`
	DeviceType string `json:"device_type"`
}

func readDevice(c echo.Context) (pushDevice, bool) {
	var d pushDevice
	err := c.Bind(&d)
	d.Token, d.DeviceType = strings.TrimSpace(d.Token), strings.TrimSpace(d.DeviceType)
	if d.DeviceType == "" {
		d.DeviceType = "web"
	}
	return d, err == nil && d.Token != "" && len(d.Token) <= maxTokenLength && len(d.DeviceType) <= 40
}

func SubscribePushHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	d, valid := readDevice(c)
	if !valid {
		return bad(c, "invalid device")
	}
	agent := c.Request().UserAgent()
	if len(agent) > 300 {
		agent = agent[:300]
	}
	if err := notifier.Repo.SaveToken(c.Request().Context(), userID, d.Token, d.DeviceType, strings.ToValidUTF8(agent, "")); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "on"})
}

func UnsubscribePushHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	d, valid := readDevice(c)
	if !valid {
		return bad(c, "invalid device")
	}
	if err := notifier.Repo.DeleteToken(c.Request().Context(), userID, d.Token); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "off"})
}

func TestPushHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	sent, err := notifier.SendNow(c.Request().Context(), userID, notify.Message{
		Title: "Notifications work", Body: "This is a test from Budget Predictor.", URL: "/", Tag: "test",
	})
	if err != nil {
		log.Printf("notify: test: %v", err)
		return c.JSON(http.StatusBadGateway, map[string]string{"error": "Firebase did not accept the message. The server log says why."})
	}
	if sent == 0 {
		return c.JSON(http.StatusConflict, map[string]string{"error": "None of your devices has notifications turned on."})
	}
	return c.JSON(http.StatusOK, map[string]int{"sent": sent})
}

func ListNotificationsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	ctx := c.Request().Context()
	page, limit, offset := pageArgs(c, defaultPageSize)
	items, total, err := notifier.Repo.Inbox(ctx, userID, limit, offset)
	if err != nil {
		return fail(c, err)
	}
	unread, err := notifier.Repo.Unread(ctx, userID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, makePage(items, total, page, limit, map[string]int{"unread": unread}))
}

func UnreadNotificationsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	n, err := notifier.Repo.Unread(c.Request().Context(), userID)
	if err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]int{"count": n})
}

// ReadNotificationsHandler marks one notification read, or all when the path has no id.
func ReadNotificationsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	if err := notifier.Repo.MarkRead(c.Request().Context(), userID, c.Param("id")); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "read"})
}

// GetNotificationPrefsHandler lists every kind with its switch; kinds never touched are on.
func GetNotificationPrefsHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	saved, err := notifier.Repo.Prefs(c.Request().Context(), userID)
	if err != nil {
		return fail(c, err)
	}
	out := make([]notify.Pref, len(notifyCategories))
	for i, name := range notifyCategories {
		out[i] = notify.Pref{Category: name, PushEnabled: true}
		for _, p := range saved {
			if p.Category == name {
				out[i] = p
			}
		}
	}
	return c.JSON(http.StatusOK, out)
}

func SetNotificationPrefHandler(c echo.Context) error {
	userID, ok := uid(c)
	if !ok {
		return nil
	}
	var req struct {
		Category    string `json:"category"`
		PushEnabled *bool  `json:"push_enabled"`
	}
	if err := c.Bind(&req); err != nil || req.PushEnabled == nil || !slices.Contains(notifyCategories, req.Category) {
		return bad(c, "invalid preference")
	}
	if err := notifier.Repo.SetPref(c.Request().Context(), userID, notify.Pref{Category: req.Category, PushEnabled: *req.PushEnabled}); err != nil {
		return fail(c, err)
	}
	return c.JSON(http.StatusOK, map[string]string{"status": "saved"})
}
