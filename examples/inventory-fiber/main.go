package main

import (
	"log"

	"inventory/routes"

	"github.com/gofiber/fiber/v2"
)

func main() {
	app := fiber.New()

	routes.PublicRoutes(app)
	routes.PrivateRoutes(app)
	routes.AdminRoutes(app)

	log.Fatal(app.Listen(":8084"))
}
