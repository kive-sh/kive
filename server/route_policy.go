// This is free and unencumbered software released into the public domain.
// Anyone is free to copy, modify, publish, use, compile, sell, or distribute
// this software for any purpose. See the LICENSE file (The Unlicense).

package server

import "net/http"

type routeClass string

const (
	routeSource        routeClass = "source"
	routeServerState   routeClass = "server_state"
	routeRuntimeAction routeClass = "runtime_action"
	routeReadOnly      routeClass = "read_only"
)

type routePolicy struct {
	Pattern string
	Class   routeClass
}

func (s *Server) handleRoute(class routeClass, pattern string, handler http.HandlerFunc) {
	s.handleRouteHandler(class, pattern, handler)
}

func (s *Server) handleRouteHandler(class routeClass, pattern string, handler http.Handler) {
	s.routePolicies = append(s.routePolicies, routePolicy{Pattern: pattern, Class: class})
	s.mux.Handle(pattern, s.withRouteLifecycle(class, pattern, handler.ServeHTTP))
}
