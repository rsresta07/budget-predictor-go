package cmd

import (
	"net/http"
	"strings"

	"github.com/golang-jwt/jwt/v5"
	"github.com/labstack/echo/v4"
)

func JWTMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c echo.Context) error {
		var tokenString string

		if cookie, err := c.Cookie("token"); err == nil && cookie.Value != "" {
			tokenString = cookie.Value
		} else {
			authHeader := c.Request().Header.Get("Authorization")
			if strings.HasPrefix(authHeader, "Bearer ") {
				tokenString = strings.TrimPrefix(authHeader, "Bearer ")
			}
		}

		if tokenString == "" {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Missing or invalid token"})
		}

		token, err := jwt.Parse(tokenString, func(token *jwt.Token) (interface{}, error) {
			return getJWTSecret(), nil
		}, jwt.WithValidMethods([]string{jwt.SigningMethodHS256.Alg()}))

		if err != nil || !token.Valid {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Invalid token"})
		}

		// Extract user_id and save it in the Echo Context
		claims, ok := token.Claims.(jwt.MapClaims)
		userID, _ := claims["user_id"].(string)
		if !ok || userID == "" {
			return c.JSON(http.StatusUnauthorized, map[string]string{"error": "Invalid token"})
		}
		c.Set("actor_id", userID)
		c.Set("user_id", userID)
		c.Set("workspace_id", userID)

		// A household member can work inside the owner's budget by naming it in X-Workspace. The
		// switch only happens when the owner has added them; account-level routes always stay personal.
		if ws := strings.TrimSpace(c.Request().Header.Get("X-Workspace")); ws != "" && ws != userID {
			ok, err := isHouseholdMember(ws, userID)
			if err != nil {
				return c.JSON(http.StatusInternalServerError, map[string]string{"error": "could not check workspace access"})
			}
			if !ok {
				return c.JSON(http.StatusForbidden, map[string]string{"error": "You do not have access to that budget"})
			}
			c.Set("workspace_id", ws)
			if !personalPath(c.Path()) {
				c.Set("user_id", ws)
			}
		}

		return next(c)
	}
}
