package main

import (
	"log"

	"bookstore/handler"
	"bookstore/store"

	"github.com/labstack/echo/v4"
)

func main() {
	e := echo.New()

	h := handler.New(store.NewMemory())
	api := e.Group("/api")
	h.Register(api)

	log.Fatal(e.Start(":8083"))
}
