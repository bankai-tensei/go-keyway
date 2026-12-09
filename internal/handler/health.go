package handler

import (
	"context"

	"github.com/bankai-tensei/go-keyway/internal/gen/api"
)

// HealthHandler serves GET and HEAD /healthz.
type HealthHandler struct{}

// NewHealthHandler returns a HealthHandler.
func NewHealthHandler() HealthHandler {
	return HealthHandler{}
}

// GetHealthz reports that the process is up. It does not check
// dependencies, so a database outage does not take the API out of rotation.
func (HealthHandler) GetHealthz(context.Context, api.GetHealthzRequestObject) (api.GetHealthzResponseObject, error) {
	return api.GetHealthz200JSONResponse{Status: "ok"}, nil
}

// HeadHealthz is GetHealthz without a body, for uptime checkers and CDNs
// that probe with HEAD.
func (HealthHandler) HeadHealthz(context.Context, api.HeadHealthzRequestObject) (api.HeadHealthzResponseObject, error) {
	return api.HeadHealthz200Response{}, nil
}
