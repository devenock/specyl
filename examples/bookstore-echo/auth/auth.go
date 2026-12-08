package auth

import (
	"net/http"
	"strings"

	"github.com/labstack/echo/v4"
)

// JWT rejects requests without a bearer token. (Token verification is omitted in this example.)
func JWT() echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c echo.Context) error {
			if !strings.HasPrefix(c.Request().Header.Get("Authorization"), "Bearer ") {
				return echo.NewHTTPError(http.StatusUnauthorized, "missing bearer token")
			}
			return next(c)
		}
	}
}
