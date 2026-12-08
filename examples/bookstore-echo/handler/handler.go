package handler

import (
	"bookstore/auth"
	"bookstore/store"

	"github.com/labstack/echo/v4"
)

type Handler struct {
	store *store.Memory
}

func New(s *store.Memory) *Handler {
	return &Handler{store: s}
}

// Register mounts every route on the group it is given; main decides the prefix.
func (h *Handler) Register(g *echo.Group) {
	jwt := auth.JWT()

	books := g.Group("/books")
	books.GET("", h.ListBooks)
	books.GET("/:id", h.GetBook)
	books.POST("", h.CreateBook, jwt)
	books.DELETE("/:id", h.DeleteBook, jwt)
	books.PUT("/:id/cover", h.UploadCover, jwt)

	reviews := books.Group("/:id/reviews")
	reviews.GET("", h.ListReviews)
	reviews.POST("", h.AddReview, jwt)

	g.GET("/health", h.Health)
}
