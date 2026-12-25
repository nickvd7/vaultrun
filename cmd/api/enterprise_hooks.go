package main

import (
	"github.com/gin-gonic/gin"

	"github.com/nickvd7/vaultrun/cmd/api/middleware"
	"github.com/nickvd7/vaultrun/internal/policy"
)

// enterpriseHooks carries optional enterprise wiring into the core router.
// The zero value — used by core-only builds, or by enterprise builds where
// no enterprise feature is configured — disables all hooks.
//
// Enterprise features (SSO: OIDC + SAML, IP allowlist) live in the separate
// vaultrun-enterprise repository and are compiled in as an overlay with:
// go build -tags enterprise. Commercial licensing: mail@030.dev
type enterpriseHooks struct {
	// registerAuthRoutes mounts the /auth/* SSO routes (OIDC login/callback,
	// SAML metadata/login/ACS, session me/logout). Nil when SSO is not
	// configured or not compiled in.
	registerAuthRoutes func(r *gin.Engine)

	// configureEngine runs once after gin.New() and before default middleware.
	// The enterprise overlay uses it for trusted-proxy CIDRs and the optional
	// IP allowlist. When nil, the router keeps SetTrustedProxies(nil).
	configureEngine func(r *gin.Engine)

	// stepHook decides whether a declared business step may happen
	// (POST /sessions/:id/steps). An overlay may set it; otherwise main fills
	// it from STEP_POLICY_URL. Nil allows every step.
	stepHook policy.StepHook
	// sessions lets /api/v1 accept an SSO session cookie in place of an API
	// key, so a user who signed in through the IdP can use the dashboard.
	// Nil when SSO is not configured.
	sessions middleware.SessionVerifier
}
