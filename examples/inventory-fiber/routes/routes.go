package routes

import (
	"inventory/controllers"
	"inventory/middleware"

	"github.com/gofiber/fiber/v2"
)

// PublicRoutes need no token.
func PublicRoutes(a *fiber.App) {
	route := a.Group("/api/v1")

	route.Get("/items", controllers.ListItems)
	route.Get("/items/:id", controllers.GetItem)
	route.Post("/auth/token", controllers.IssueToken)
}

// PrivateRoutes require a bearer token.
func PrivateRoutes(a *fiber.App) {
	route := a.Group("/api/v1")

	route.Post("/items", middleware.JWTProtected(), controllers.CreateItem)
	route.Put("/items/:id", middleware.JWTProtected(), controllers.UpdateItem)
	route.Delete("/items/:id", middleware.JWTProtected(), controllers.DeleteItem)
	route.Patch("/items/:id/stock", middleware.JWTProtected(), controllers.AdjustStock)
}

// AdminRoutes are for back-office integrations that authenticate with an API key.
func AdminRoutes(a *fiber.App) {
	admin := a.Group("/api/v1/admin", middleware.APIKeyAuth())

	admin.Get("/export", controllers.ExportItems)
}
