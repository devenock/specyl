package controllers

import (
	"inventory/models"

	"github.com/gofiber/fiber/v2"
)

// IssueToken exchanges credentials for a bearer token. (Credential checks are omitted in this example.)
func IssueToken(c *fiber.Ctx) error {
	var creds models.Credentials
	if err := c.BodyParser(&creds); err != nil {
		return c.Status(fiber.StatusBadRequest).JSON(fiber.Map{"error": true, "msg": err.Error()})
	}
	return c.JSON(fiber.Map{"error": false, "access_token": "example-token-for-" + creds.Username, "expires_in": 3600})
}
