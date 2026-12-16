package remotemcp

import (
	"context"
	"encoding/json"
	"net/netip"
	"strings"
	"testing"
)

type stubResolver map[string][]netip.Addr

func (s stubResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	return s[host], nil
}

func TestValidateCustomMCPEndpointSSRFPolicy(t *testing.T) {
	ctx := context.Background()
	res := stubResolver{
		"qc.internal":      {netip.MustParseAddr("10.0.5.12")},
		"public.example":   {netip.MustParseAddr("93.184.216.34")},
		"imds.evil":        {netip.MustParseAddr("169.254.169.254")},
		"imds6.evil":       {netip.MustParseAddr("fd00:ec2::254")},
		"loopback.service": {netip.MustParseAddr("127.0.0.1")},
	}

	// Default (unset env): private HTTP denied, public HTTPS allowed.
	t.Setenv(CustomMCPAllowedHostsEnv, "")
	if _, _, err := ValidateCustomMCPEndpoint(ctx, "http://qc.internal:9100/mcp", res); err == nil {
		t.Fatal("expected private HTTP endpoint to be denied when allowlist is unset")
	}
	if _, allowPrivate, err := ValidateCustomMCPEndpoint(ctx, "https://public.example/mcp", res); err != nil || allowPrivate {
		t.Fatalf("expected public HTTPS endpoint allowed with allowPrivate=false, got err=%v allowPrivate=%v", err, allowPrivate)
	}

	// With explicit allowlist: matching intranet HTTP allowed, metadata & control-plane loopback still blocked!
	t.Setenv(CustomMCPAllowedHostsEnv, "*.internal,imds.evil,imds6.evil,169.254.169.254,loopback.service")
	t.Setenv("PORT", "8080")
	if _, allowPrivate, err := ValidateCustomMCPEndpoint(ctx, "http://qc.internal:9100/mcp", res); err != nil || !allowPrivate {
		t.Fatalf("expected allowlisted intranet HTTP endpoint allowed, got err=%v allowPrivate=%v", err, allowPrivate)
	}
	if _, _, err := ValidateCustomMCPEndpoint(ctx, "http://imds.evil/latest/meta-data", res); err == nil {
		t.Fatal("expected IPv4 cloud metadata to be permanently blocked even when allowlisted")
	}
	if _, _, err := ValidateCustomMCPEndpoint(ctx, "http://169.254.169.254/latest/meta-data", res); err == nil {
		t.Fatal("expected literal IPv4 cloud metadata to be permanently blocked")
	}
	if _, _, err := ValidateCustomMCPEndpoint(ctx, "http://imds6.evil/latest/meta-data", res); err == nil {
		t.Fatal("expected IPv6 cloud metadata to be permanently blocked even when allowlisted")
	}
	if _, _, err := ValidateCustomMCPEndpoint(ctx, "http://loopback.service:8080/api/workspaces", res); err == nil {
		t.Fatal("expected Multica control-plane loopback port to be blocked")
	}
	if _, allowPrivate, err := ValidateCustomMCPEndpoint(ctx, "http://loopback.service:9100/mcp", res); err != nil || !allowPrivate {
		t.Fatalf("expected non-control-plane allowlisted loopback port allowed, got err=%v allowPrivate=%v", err, allowPrivate)
	}
}

func TestCompiledToolSchemaAndRedaction(t *testing.T) {
	schema := json.RawMessage(`{
		"type": "object",
		"properties": {
			"image_id": {"type": "string", "minLength": 1},
			"threshold": {"type": "number", "minimum": 0, "maximum": 1}
		},
		"required": ["image_id"],
		"additionalProperties": false
	}`)
	compiled, err := CompileToolSchema(schema)
	if err != nil {
		t.Fatalf("CompileToolSchema failed: %v", err)
	}
	if err := compiled.ValidateArguments(json.RawMessage(`{"image_id":"img-1","threshold":0.75}`)); err != nil {
		t.Fatalf("expected valid args to pass, got %v", err)
	}
	if err := compiled.ValidateArguments(json.RawMessage(`{"threshold":0.5}`)); err == nil {
		t.Fatal("expected missing required field to fail schema validation")
	}
	if err := compiled.ValidateArguments(json.RawMessage(`{"image_id":"img-1","extra":"bad"}`)); err == nil {
		t.Fatal("expected additionalProperties=false violation to fail")
	}
	if err := compiled.ValidateArguments(json.RawMessage(`{"image_id":"img-1","threshold":2.5}`)); err == nil {
		t.Fatal("expected out-of-range number to fail schema validation")
	}

	sha, preview := RedactAndPreviewArguments(json.RawMessage(`{"image_id":"img-1","api_key":"super-secret","nested":{"authorization":"Bearer xyz"}}`))
	if !strings.HasPrefix(sha, "sha256:") {
		t.Fatalf("expected sha256 digest, got %q", sha)
	}
	if strings.Contains(preview, "super-secret") || strings.Contains(preview, "Bearer xyz") {
		t.Fatalf("expected secrets redacted from preview, got %s", preview)
	}
	if !strings.Contains(preview, "[REDACTED]") || !strings.Contains(preview, "img-1") {
		t.Fatalf("unexpected redacted preview: %s", preview)
	}
}
