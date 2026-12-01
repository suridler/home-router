package api

// WebSettingsResponse contains no bootstrap token or generated environment.
type WebSettingsResponse struct {
	ExporterURL    string `json:"exporterURL"`
	Enabled        bool   `json:"enabled"`
	Host           string `json:"host"`
	Port           int    `json:"port"`
	ControlEnabled bool   `json:"controlEnabled"`
}

type WebAuthStatusResponse struct {
	Initialized bool   `json:"initialized"`
	Login       string `json:"login,omitempty"`
}
type WebAuthInitializeRequest struct {
	Token    string `json:"token"`
	Login    string `json:"login"`
	Password string `json:"password"`
}
type WebAuthLoginRequest struct {
	Login    string `json:"login"`
	Password string `json:"password"`
}
type WebAuthValidateRequest struct {
	SessionToken string `json:"sessionToken"`
	CSRFToken    string `json:"csrfToken,omitempty"`
	RequireCSRF  bool   `json:"requireCSRF"`
}
type WebAuthLogoutRequest struct {
	SessionToken string `json:"sessionToken"`
}
type WebAuthSessionResponse struct {
	SessionToken string `json:"sessionToken"`
	CSRFToken    string `json:"csrfToken"`
	ExpiresAt    int64  `json:"expiresAt"`
}
type WebAuthValidateResponse struct {
	Valid bool `json:"valid"`
}
type WebAuthInitializationResponse struct {
	Token     string `json:"token"`
	ExpiresAt int64  `json:"expiresAt"`
}
