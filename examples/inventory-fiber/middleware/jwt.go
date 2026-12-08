package middleware

import (
	"crypto/subtle"
	"os"
	"strings"

	"github.com/gofiber/fiber/v2"
)

// JWTProtected rejects requests without a bearer token. (Token verification is omitted in this example.)
func JWTProtected() fiber.Handler {
	return func(c *fiber.Ctx) error {
		if !strings.HasPrefix(c.Get("Authorization"), "Bearer ") {
			return fiber.NewError(fiber.StatusUnauthorized, "missing bearer token")
		}
		return c.Next()
	}
}

// APIKeyAuth accepts requests whose X-API-Key header matches the ADMIN_API_KEY environment variable.
func APIKeyAuth() fiber.Handler {
	return func(c *fiber.Ctx) error {
		want := os.Getenv("ADMIN_API_KEY")
		got := c.Get("X-API-Key")
		if want == "" || subtle.ConstantTimeCompare([]byte(got), []byte(want)) != 1 {
			return fiber.NewError(fiber.StatusUnauthorized, "invalid API key")
		}
		return c.Next()
	}
}
