package model

import "time"

// Genre classifies a book.
type Genre string

const (
	GenreFiction    Genre = "fiction"
	GenreNonFiction Genre = "non-fiction"
	GenrePoetry     Genre = "poetry"
)

type Author struct {
	ID   uint   `json:"id"`
	Name string `json:"name"`
}

type Book struct {
	ID        uint      `json:"id"`
	Title     string    `json:"title"`
	ISBN      string    `json:"isbn"`
	Genre     Genre     `json:"genre"`
	Price     float64   `json:"price"`
	Author    Author    `json:"author"`
	CreatedAt time.Time `json:"createdAt"`
}

type Review struct {
	ID      uint   `json:"id"`
	BookID  uint   `json:"bookId"`
	Rating  int    `json:"rating"`
	Comment string `json:"comment"`
}
