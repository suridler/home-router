package selfupdate

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"home-router/xray-core-helper/internal/api"
	"home-router/xray-core-helper/internal/httpapi"
	"home-router/xray-core-helper/internal/webauth"
)

func TestUpdateGatesKeepFixedAuthEndpointsAvailable(t *testing.T) {
	paths := []string{"status", "initialization", "reset", "initialize", "login", "validate", "logout"}
	for _, state := range []string{"preparing", "launching", "applying", "verifying", "failed", "interrupted"} {
		t.Run(state, func(t *testing.T) {
			env, s, _ := coreUpgradeFixture(t)
			s.State = "running"
			if err := env.e.saveXrayUpgrade(s); err != nil {
				t.Fatal(err)
			}
			if err := env.e.Store.Save(&Operation{SchemaVersion: 1, ID: ID(), State: state}); err != nil {
				t.Fatal(err)
			}
			next := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(204) })
			h := env.e.Wrap(next)
			for _, path := range paths {
				r := httptest.NewRecorder()
				method := "POST"
				if path == "status" {
					method = "GET"
				}
				h.ServeHTTP(r, httptest.NewRequest(method, "/v1/web/auth/"+path, nil))
				if r.Code != 204 {
					t.Fatalf("auth %s blocked: %d", path, r.Code)
				}
			}
			for _, path := range []string{"/v1/xray/config", "/v1/web/auth/reset-extra", "/v1/web/auth/reset/extra"} {
				r := httptest.NewRecorder()
				h.ServeHTTP(r, httptest.NewRequest("POST", path, nil))
				if r.Code != 409 {
					t.Fatalf("mutation gate bypassed: %s %d", path, r.Code)
				}
			}
			s.State = "failed"
			env.e.saveXrayUpgrade(s)
			r := httptest.NewRecorder()
			h.ServeHTTP(r, httptest.NewRequest("POST", "/v1/xray/config", nil))
			if r.Code != 409 || !strings.Contains(r.Body.String(), "update_pending") {
				t.Fatal("helper update gate bypassed")
			}
		})
	}
}

func TestMaintenanceAuthResetInitializeAndValidate(t *testing.T) {
	env := newLifecycleEnv(t)
	if err := env.e.Store.Save(&Operation{SchemaVersion: 1, ID: ID(), State: "failed"}); err != nil {
		t.Fatal(err)
	}
	auth, err := webauth.Open(context.Background(), filepath.Join(t.TempDir(), "auth.db"))
	if err != nil {
		t.Fatal(err)
	}
	defer auth.Close()
	h := env.e.MaintenanceServer("test", nil, httpapi.NewWebAuthHandler(auth)).Handler
	reset := httptest.NewRecorder()
	h.ServeHTTP(reset, httptest.NewRequest("POST", "/v1/web/auth/reset", nil))
	if reset.Code != 200 {
		t.Fatalf("reset status: %d", reset.Code)
	}
	var initialization api.WebAuthInitializationResponse
	if err := json.Unmarshal(reset.Body.Bytes(), &initialization); err != nil {
		t.Fatal(err)
	}
	if initialization.Token == "" {
		t.Fatal("no initialization token")
	}
	payload, _ := json.Marshal(api.WebAuthInitializeRequest{Token: initialization.Token, Login: "operator", Password: "fixture-password-123"})
	initialized := httptest.NewRecorder()
	h.ServeHTTP(initialized, httptest.NewRequest("POST", "/v1/web/auth/initialize", strings.NewReader(string(payload))))
	if initialized.Code != 200 {
		t.Fatalf("initialization status: %d", initialized.Code)
	}
	var session api.WebAuthSessionResponse
	if err := json.Unmarshal(initialized.Body.Bytes(), &session); err != nil {
		t.Fatal(err)
	}
	payload, _ = json.Marshal(api.WebAuthValidateRequest{SessionToken: session.SessionToken, CSRFToken: session.CSRFToken, RequireCSRF: true})
	validate := func() bool {
		r := httptest.NewRecorder()
		h.ServeHTTP(r, httptest.NewRequest("POST", "/v1/web/auth/validate", strings.NewReader(string(payload))))
		var valid api.WebAuthValidateResponse
		if r.Code != 200 || json.Unmarshal(r.Body.Bytes(), &valid) != nil {
			t.Fatalf("validation status: %d", r.Code)
		}
		return valid.Valid
	}
	if !validate() {
		t.Fatal("new session is invalid")
	}
	h.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest("POST", "/v1/web/auth/reset", nil))
	if validate() {
		t.Fatal("reset did not revoke the previous session")
	}
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest("POST", "/v1/xray/config", nil))
	if r.Code != 409 {
		t.Fatal("ordinary writes unblocked", r.Code)
	}
}

func TestMaintenanceStillServesUpdateRecoveryWithoutAuthDatabase(t *testing.T) {
	env := newLifecycleEnv(t)
	h := env.e.MaintenanceServer("test", nil, httpapi.NewWebAuthHandler(nil)).Handler
	r := httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest("POST", "/v1/web/auth/reset", nil))
	if r.Code != 503 || !strings.Contains(r.Body.String(), "web_auth_unavailable") {
		t.Fatal("auth unavailable not reported", r.Code)
	}
	r = httptest.NewRecorder()
	h.ServeHTTP(r, httptest.NewRequest("GET", "/v1/update", nil))
	if r.Code != 200 {
		t.Fatal("update recovery blocked", r.Code)
	}
}
