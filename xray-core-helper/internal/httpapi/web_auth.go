package httpapi

import (
	"context"
	"errors"
	"log"
	"net/http"
	"time"

	"home-router/xray-core-helper/internal/api"
	"home-router/xray-core-helper/internal/webauth"
)

type WebAuthService interface {
	Status(context.Context) (webauth.Status, error)
	IssueInitialization(context.Context) (string, time.Time, error)
	Initialize(context.Context, string, string, string) (webauth.Session, error)
	Login(context.Context, string, string) (webauth.Session, error)
	Validate(context.Context, string, string, bool) (bool, error)
	Logout(context.Context, string) error
	Reset(context.Context) (string, time.Time, error)
}

// NewWebAuthHandler reuses the ordinary auth contract in installation recovery
// without constructing configuration writers or background jobs.
func NewWebAuthHandler(service WebAuthService) http.Handler {
	mux := http.NewServeMux()
	registerWebAuth(mux, service)
	return limitRequestBody(mux)
}

func registerWebAuth(mux *http.ServeMux, service WebAuthService) {
	unavailable := func(w http.ResponseWriter) bool {
		if service == nil {
			writeAPIError(w, 503, "web_auth_unavailable", "web authentication is unavailable")
			return true
		}
		return false
	}
	mux.HandleFunc("/v1/web/auth/status", methods(map[string]http.HandlerFunc{http.MethodGet: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		status, err := service.Status(r.Context())
		if err != nil {
			writeAPIError(w, 503, "web_auth_unavailable", "web authentication is unavailable")
			return
		}
		writeJSON(w, 200, api.WebAuthStatusResponse{Initialized: status.Initialized, Login: status.Login})
	}}))
	mux.HandleFunc("/v1/web/auth/initialize", methods(map[string]http.HandlerFunc{http.MethodPost: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		request, ok := decodeBody[api.WebAuthInitializeRequest](w, r)
		if !ok {
			return
		}
		session, err := service.Initialize(r.Context(), request.Token, request.Login, request.Password)
		if webAuthError(w, err) {
			log.Printf("web authentication initialization rejected")
			return
		}
		log.Printf("web authentication initialized")
		writeWebSession(w, session)
	}}))
	mux.HandleFunc("/v1/web/auth/login", methods(map[string]http.HandlerFunc{http.MethodPost: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		request, ok := decodeBody[api.WebAuthLoginRequest](w, r)
		if !ok {
			return
		}
		session, err := service.Login(r.Context(), request.Login, request.Password)
		if webAuthError(w, err) {
			log.Printf("web authentication login rejected")
			return
		}
		log.Printf("web authentication login succeeded")
		writeWebSession(w, session)
	}}))
	mux.HandleFunc("/v1/web/auth/validate", methods(map[string]http.HandlerFunc{http.MethodPost: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		request, ok := decodeBody[api.WebAuthValidateRequest](w, r)
		if !ok {
			return
		}
		valid, err := service.Validate(r.Context(), request.SessionToken, request.CSRFToken, request.RequireCSRF)
		if err != nil {
			writeAPIError(w, 503, "web_auth_unavailable", "web authentication is unavailable")
			return
		}
		writeJSON(w, 200, api.WebAuthValidateResponse{Valid: valid})
	}}))
	mux.HandleFunc("/v1/web/auth/logout", methods(map[string]http.HandlerFunc{http.MethodPost: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		request, ok := decodeBody[api.WebAuthLogoutRequest](w, r)
		if !ok {
			return
		}
		if err := service.Logout(r.Context(), request.SessionToken); err != nil {
			writeAPIError(w, 503, "web_auth_unavailable", "web authentication is unavailable")
			return
		}
		log.Printf("web authentication logout")
		writeJSON(w, 200, map[string]bool{"loggedOut": true})
	}}))
	mux.HandleFunc("/v1/web/auth/initialization", methods(map[string]http.HandlerFunc{http.MethodPost: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		if r.ContentLength > 0 {
			writeAPIError(w, 400, "invalid_request", "request body must be empty")
			return
		}
		token, expires, err := service.IssueInitialization(r.Context())
		if webAuthError(w, err) {
			return
		}
		writeJSON(w, 200, api.WebAuthInitializationResponse{Token: token, ExpiresAt: expires.Unix()})
	}}))
	mux.HandleFunc("/v1/web/auth/reset", methods(map[string]http.HandlerFunc{http.MethodPost: func(w http.ResponseWriter, r *http.Request) {
		if unavailable(w) {
			return
		}
		if r.ContentLength > 0 {
			writeAPIError(w, 400, "invalid_request", "request body must be empty")
			return
		}
		token, expires, err := service.Reset(r.Context())
		if webAuthError(w, err) {
			return
		}
		log.Printf("web authentication reset; all sessions revoked")
		writeJSON(w, 200, api.WebAuthInitializationResponse{Token: token, ExpiresAt: expires.Unix()})
	}}))
}

func writeWebSession(w http.ResponseWriter, session webauth.Session) {
	writeJSON(w, 200, api.WebAuthSessionResponse{SessionToken: session.Token, CSRFToken: session.CSRFToken, ExpiresAt: session.ExpiresAt.Unix()})
}
func webAuthError(w http.ResponseWriter, err error) bool {
	if err == nil {
		return false
	}
	switch {
	case errors.Is(err, webauth.ErrAlreadyInitialized):
		writeAPIError(w, 409, "web_auth_initialized", "web authentication is already initialized")
	case errors.Is(err, webauth.ErrNotInitialized):
		writeAPIError(w, 409, "web_auth_not_initialized", "web authentication is not initialized")
	case errors.Is(err, webauth.ErrInvalidCredentials):
		writeAPIError(w, 401, "invalid_credentials", "invalid login or password")
	case errors.Is(err, webauth.ErrInvalidToken):
		writeAPIError(w, 401, "initialization_token_invalid", "initialization token is invalid or expired")
	case errors.Is(err, webauth.ErrInvalidInput):
		writeAPIError(w, 400, "invalid_request", "login or password does not meet requirements")
	case errors.Is(err, webauth.ErrRateLimited):
		writeAPIError(w, 429, "login_rate_limited", "too many login attempts; try again later")
	default:
		writeAPIError(w, 503, "web_auth_unavailable", "web authentication is unavailable")
	}
	return true
}
