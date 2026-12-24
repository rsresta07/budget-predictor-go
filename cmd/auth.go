package cmd

import (
	"budget-predictor/db"
	"net/http"
	"os"
	"time"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
)

const sessionLength = 30 * 24 * time.Hour

func getJWTSecret() []byte {
	return []byte(os.Getenv("JWT_SECRET"))
}

func authCookie(c echo.Context, value string, maxAge int) *http.Cookie {
	return &http.Cookie{
		Name:     "token",
		Value:    value,
		Path:     "/",
		MaxAge:   maxAge,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
		// Hosts such as Render end TLS at their proxy; Scheme() also reads X-Forwarded-Proto.
		Secure: c.Scheme() == "https",
	}
}

// startSession signs our own token for the user and sets it as an HttpOnly cookie.
func startSession(c echo.Context, userID string) error {
	token := jwt.NewWithClaims(jwt.SigningMethodHS256, jwt.MapClaims{
		"user_id": userID,
		"exp":     time.Now().Add(sessionLength).Unix(),
	})
	signed, err := token.SignedString(getJWTSecret())
	if err != nil {
		return err
	}
	c.SetCookie(authCookie(c, signed, int(sessionLength.Seconds())))
	return nil
}

// LogoutHandler clears the auth cookie.
func LogoutHandler(c echo.Context) error {
	c.SetCookie(authCookie(c, "", -1))
	return c.JSON(http.StatusOK, map[string]string{"status": "logged out"})
}

// MeHandler returns the signed-in person's profile.
func MeHandler(c echo.Context) error {
	userID, _ := c.Get("user_id").(string)
	var me struct {
		ID      string `json:"user_id" db:"id"`
		Email   string `json:"email" db:"email"`
		Name    string `json:"name" db:"name"`
		Picture string `json:"picture" db:"picture"`
	}
	if err := db.DB.Get(&me, `SELECT id, email, name, picture FROM users WHERE id = $1`, userID); err != nil {
		return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Account not found"})
	}
	return c.JSON(http.StatusOK, me)
}
