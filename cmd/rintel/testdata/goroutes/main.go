package main

import (
	"net/http"

	"github.com/go-chi/chi/v5"
)

func health(w http.ResponseWriter, r *http.Request) {}
func list(w http.ResponseWriter, r *http.Request)   {}
func create(w http.ResponseWriter, r *http.Request) {}
func show(w http.ResponseWriter, r *http.Request)   {}
func admin(w http.ResponseWriter, r *http.Request)  {}

func routes() {
	r := chi.NewRouter()
	r.Get("/health", health)
	r.Route("/api", func(r chi.Router) {
		r.Get("/users", list)
		r.Route("/users", func(r chi.Router) {
			r.Post("/", create)
			r.With().Get("/{id}", show)
		})
		r.Group(func(r chi.Router) {
			r.Get("/admin", admin)
		})
	})
	v2 := r.Route("/v2", nil)
	v2.Get("/users", list)
}

func main() { routes() }
