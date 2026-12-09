// Package handler implements the generated api.StrictServerInterface.
//
// Server embeds one handler struct per resource (HealthHandler,
// NoteHandler, ...), each in its own file <resource>.go. Handlers stay
// thin: translate the generated request object into a service call and the
// result into a generated response object. On failure they simply
// `return nil, err`; internal/apperr turns the error into problem+json.
//
// The gen:insert markers below are where `go run ./tools/gen resource`
// appends code. Keep each marker exactly once (checked by
// `go run ./tools/gen check`).
package handler

import (
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// Server is the single implementation of api.StrictServerInterface.
type Server struct {
	HealthHandler
	NoteHandler
	BookmarkHandler
	// gen:insert:handler-fields
}

// Deps lists the services the handlers need. internal/app fills it.
type Deps struct {
	NoteService     *service.NoteService
	BookmarkService *service.BookmarkService
	// gen:insert:handler-deps
}

// NewServer builds the Server from its dependencies.
func NewServer(deps Deps) *Server {
	return &Server{
		HealthHandler:   NewHealthHandler(),
		NoteHandler:     NewNoteHandler(deps.NoteService),
		BookmarkHandler: NewBookmarkHandler(deps.BookmarkService),
		// gen:insert:handler-init
	}
}

// Compile-time check that Server implements every operation in
// api/openapi.yaml. A new operation without a handler fails here.
var _ api.StrictServerInterface = (*Server)(nil)
