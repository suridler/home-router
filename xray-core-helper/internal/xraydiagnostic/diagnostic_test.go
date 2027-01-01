package xraydiagnostic

import (
	"strings"
	"testing"
)

func TestSummaryPreservesCausesAndPositionsWithoutConfigValues(t *testing.T) {
	output := `Failed to start: main: failed to load config files: [/private/config.json] > infra/conf: failed to build routing config > failed to load GeoIP > list not found: secret-list at line 42 char 17
 invalid UUID: 12345678-1234-1234-1234-123456789abc
 {"password":"very-private", "privateKey":"private-value", "custom":"unlabelled-secret"}
 vless://credentials@host`
	got := Summary([]byte(output))
	for _, want := range []string{"failed to load config", "failed to build routing config", "failed to load geoip", "list not found", "at line 42 char 17", "invalid uuid"} {
		if !strings.Contains(got, want) {
			t.Errorf("missing %q in %q", want, got)
		}
	}
	for _, secret := range []string{"/private", "secret-list", "12345678", "very-private", "private-value", "unlabelled-secret", "credentials"} {
		if strings.Contains(got, secret) {
			t.Errorf("exposed %q in %q", secret, got)
		}
	}
	if got := Summary([]byte("arbitrary secret with no recognized cause")); !strings.Contains(got, "не содержит") {
		t.Fatal(got)
	}
}

func TestCaptureBoundsOutput(t *testing.T) {
	var c Capture
	raw := []byte(strings.Repeat("x", 100000))
	if n, err := c.Write(raw); n != len(raw) || err != nil {
		t.Fatal(n, err)
	}
	if len(c.data) != 64<<10 {
		t.Fatal(len(c.data))
	}
	if n, _ := c.Write(raw); n != len(raw) {
		t.Fatal(n)
	}
}
