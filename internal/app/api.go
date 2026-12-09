// Package app wires the application together by hand. There is no DI
// container and no reflection: every dependency is constructed here and
// passed explicitly. Interface satisfaction (repository implementation →
// service interface) is checked by the compiler at the assignments below.
//
// The gen:insert markers are where `go run ./tools/gen resource` appends
// wiring. Keep each marker exactly once (checked by `go run ./tools/gen check`).
package app

import (
	"context"
	"fmt"
	"log/slog"
	"net/http"

	"github.com/getkin/kin-openapi/openapi3"
	"github.com/getkin/kin-openapi/openapi3filter"
	nethttpmiddleware "github.com/oapi-codegen/nethttp-middleware"

	"github.com/bankai-tensei/go-keyway/internal/apperr"
	"github.com/bankai-tensei/go-keyway/internal/gen/api"
	"github.com/bankai-tensei/go-keyway/internal/handler"
	"github.com/bankai-tensei/go-keyway/internal/platform/config"
	"github.com/bankai-tensei/go-keyway/internal/platform/httpmw"
	"github.com/bankai-tensei/go-keyway/internal/repository/dynamo"
	"github.com/bankai-tensei/go-keyway/internal/repository/pg"
	"github.com/bankai-tensei/go-keyway/internal/service"
)

// Cleanup releases resources acquired by a constructor (connection pools,
// ...). Call it once on shutdown.
type Cleanup = func(context.Context) error

// NewAPI builds the HTTP handler of cmd/api.
func NewAPI(ctx context.Context, cfg config.API, log *slog.Logger) (http.Handler, Cleanup, error) {
	c, cleanup, err := newCore(ctx, cfg.Postgres, cfg.Dynamo, cfg.Jobs, cfg.Services, log)
	if err != nil {
		return nil, nil, err
	}
	h, err := newAPIHandler(cfg, log, handler.NewServer(c.services))
	if err != nil {
		_ = cleanup(ctx)
		return nil, nil, err
	}
	return h, cleanup, nil
}

// newServices builds every repository and service on the stores. It is
// THE place where resources are wired: NewAPI, NewWorker and NewCron all
// call it (through newCore), so job and cron handlers use the same services
// as the HTTP handlers. handler.Deps is the set of all services.
//
// jobs is the enqueuer services receive (service.JobEnqueuer); pass it to
// the New<Resource>Service of a service that enqueues jobs. log is for
// services that log (pass it to their constructor). cfg holds the
// business-rule settings (config.Services, the same in every entrypoint).
func newServices(st *stores, jobs service.JobEnqueuer, cfg config.Services, log *slog.Logger) handler.Deps {
	pgDB, dynamoDB := st.pgDB, st.dynamo
	_, _ = pgDB, dynamoDB // used by the lines below; keeps a tree without pg or dynamo resources compiling

	// Repositories (one per resource).
	noteRepo := pg.NewNoteRepository(pgDB)
	bookmarkRepo := dynamo.NewBookmarkRepository(dynamoDB)
	// gen:insert:app-repositories

	// Services (one per resource).
	noteService := service.NewNoteService(noteRepo, pgDB, service.Now, service.NewID, jobs, pg.NewNoteIndexRepository(pgDB), cfg.NotesRetention, log)
	bookmarkService := service.NewBookmarkService(bookmarkRepo, service.NoTx{}, service.Now, service.NewID)
	// gen:insert:app-services

	return handler.Deps{
		NoteService:     noteService,
		BookmarkService: bookmarkService,
		// gen:insert:app-handler-deps
	}
}

// namedMiddleware gives each middleware a name so the order is visible in
// one place and asserted by TestMiddlewareOrder.
type namedMiddleware struct {
	name string
	mw   httpmw.Middleware
}

// newAPIHandler builds the router and the middleware chain around si.
func newAPIHandler(cfg config.API, log *slog.Logger, si api.StrictServerInterface) (http.Handler, error) {
	errs := apperr.NewResponder(log)

	spec, err := api.GetSpec()
	if err != nil {
		return nil, fmt.Errorf("app: load embedded OpenAPI spec: %w", err)
	}
	// The servers list would make the validator match on Host, which
	// differs behind API Gateway and locally.
	spec.Servers = nil

	router := api.HandlerWithOptions(
		api.NewStrictHandlerWithOptions(si, nil, api.StrictHTTPServerOptions{
			RequestErrorHandlerFunc:  errs.RequestError,
			ResponseErrorHandlerFunc: errs.Write,
		}),
		api.StdHTTPServerOptions{
			BaseRouter:       http.NewServeMux(),
			ErrorHandlerFunc: errs.ParamError,
		},
	)

	chain := apiMiddleware(cfg, log, errs, nethttpmiddleware.OapiRequestValidatorWithOptions(spec, requestValidatorOptions(errs)))
	mws := make([]httpmw.Middleware, 0, len(chain))
	for _, m := range chain {
		mws = append(mws, m.mw)
	}
	return httpmw.Chain(router, mws...), nil
}

// requestValidatorOptions configures the OpenAPI request validator (the
// openapi-validator middleware).
func requestValidatorOptions(errs *apperr.Responder) *nethttpmiddleware.Options {
	return &nethttpmiddleware.Options{
		Options: openapi3filter.Options{
			// Security schemes are checked by the authenticate middleware,
			// not by the validator.
			AuthenticationFunc: openapi3filter.NoopAuthenticationFunc,
			// kin-openapi does not check `format: uuid` by default, so a
			// malformed UUID in a body field would pass validation and fail
			// later in JSON decoding, without errors[].field. Checking it
			// here reports it like any other schema violation, with its
			// pointer (path and query UUIDs too, by parameter name). It is
			// registered per validator, not with the process-global
			// openapi3.DefineStringFormatValidator.
			SchemaValidationOptions: []openapi3.SchemaValidationOption{
				openapi3.WithStringFormatValidator("uuid", openapi3.NewRegexpFormatValidator(openapi3.FormatOfStringForUUIDOfRFC9562)),
			},
		},
		ErrorHandlerWithOpts: errs.ValidationError,
	}
}

// apiMiddleware is THE middleware chain of the API, outermost first. The
// validator sits outside the ServeMux so unknown paths and wrong methods
// also get problem+json responses.
func apiMiddleware(cfg config.API, log *slog.Logger, errs *apperr.Responder, validator httpmw.Middleware) []namedMiddleware {
	return []namedMiddleware{
		{"request-id", httpmw.RequestID()},                      // first: everything below logs with the ID
		{"access-log", httpmw.AccessLog(log)},                   // outside recover so panicked requests are logged as 500
		{"recover", httpmw.Recover(log, errs.Write)},            // panic → 500 problem+json
		{"body-limit", httpmw.BodyLimit(cfg.MaxBodyBytes)},      // before anything reads the body
		{"single-json-body", httpmw.SingleJSONBody(errs.Write)}, // no data after the JSON value
		{"authenticate", authenticate()},                        // placeholder
		{"openapi-validator", validator},                        // unknown path/method, schema violations
	}
}

// authenticate is the authentication hook. It is a no-op for now: JWT
// verification goes here later (verify the token, put the principal on the
// context, write a 401 through apperr on failure).
func authenticate() httpmw.Middleware {
	return func(next http.Handler) http.Handler { return next }
}
