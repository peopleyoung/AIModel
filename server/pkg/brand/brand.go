// Package brand centralizes user-visible product branding strings so UI,
// emails, prompts, and runtime messages present a consistent self-developed
// product identity (AIModel).
package brand

import (
	"os"
	"strings"
)

const (
	DefaultProductName    = "AIModel"
	DefaultEngineName     = "AIModel 智能引擎"
	DefaultEngineNameEN   = "AIModel Engine"
	DefaultAssistantName  = "AIModel 助手"
	DefaultSupportEmail   = "noreply@aimodel.local"
	DefaultAppURL         = "http://localhost:3000"
	DefaultWebhookUA      = "AIModel-Hooks/1"
)

// ProductName returns the configured product display name.
func ProductName() string {
	if v := strings.TrimSpace(os.Getenv("AIMODEL_BRAND_NAME")); v != "" {
		return v
	}
	return DefaultProductName
}

// SupportEmail returns the default sender email for transactional messages.
func SupportEmail() string {
	if v := strings.TrimSpace(os.Getenv("AIMODEL_SUPPORT_EMAIL")); v != "" {
		return v
	}
	return DefaultSupportEmail
}
