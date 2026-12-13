// Package chi is a stand-in with the shape of the real router, so the test needs nothing from the module cache.
package chi

import "net/http"

type Router interface {
	Get(pattern string, h http.HandlerFunc)
	Post(pattern string, h http.HandlerFunc)
	Route(pattern string, fn func(r Router)) Router
	Group(fn func(r Router)) Router
	With(middlewares ...func(http.Handler) http.Handler) Router
}

type Mux struct{}

func NewRouter() *Mux                                                     { return &Mux{} }
func (m *Mux) Get(pattern string, h http.HandlerFunc)                     {}
func (m *Mux) Post(pattern string, h http.HandlerFunc)                    {}
func (m *Mux) Route(pattern string, fn func(r Router)) Router             { return m }
func (m *Mux) Group(fn func(r Router)) Router                             { return m }
func (m *Mux) With(middlewares ...func(http.Handler) http.Handler) Router { return m }
