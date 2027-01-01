package api

// IsWebAuthPath identifies only the fixed authentication endpoints. Session
// management must remain available to reach an installation/recovery panel.
func IsWebAuthPath(path string) bool {
	switch path {
	case "/v1/web/auth/status", "/v1/web/auth/initialization", "/v1/web/auth/reset",
		"/v1/web/auth/initialize", "/v1/web/auth/login", "/v1/web/auth/validate", "/v1/web/auth/logout":
		return true
	default:
		return false
	}
}
