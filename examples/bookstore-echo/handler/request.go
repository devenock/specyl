package handler

import (
	"bookstore/model"

	"github.com/labstack/echo/v4"
)

type bookCreateRequest struct {
	Book struct {
		Title    string      `json:"title" validate:"required,max=200"`
		ISBN     string      `json:"isbn" validate:"required,len=13"`
		Genre    model.Genre `json:"genre" validate:"required"`
		Price    float64     `json:"price" validate:"gte=0"`
		AuthorID uint        `json:"authorId" validate:"required"`
	} `json:"book"`
}

// bind decodes and validates the request, then copies it onto b.
func (r *bookCreateRequest) bind(c echo.Context, b *model.Book) error {
	if err := c.Bind(r); err != nil {
		return err
	}
	b.Title = r.Book.Title
	b.ISBN = r.Book.ISBN
	b.Genre = r.Book.Genre
	b.Price = r.Book.Price
	b.Author = model.Author{ID: r.Book.AuthorID}
	return nil
}

type reviewCreateRequest struct {
	Rating  int    `json:"rating" validate:"required,min=1,max=5"`
	Comment string `json:"comment" validate:"max=2000"`
}
