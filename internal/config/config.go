// Package config holds CLI connection settings.
package config

import "os"

// Config is the resolved connection configuration for one invocation.
// Token is the legacy full-access or data-scope token; the scoped
// tokens, when set, are used for their routes instead.
type Config struct {
	URL          string
	Token        string
	ObserveToken string
	ToolsToken   string
	AdminToken   string
	Plain        bool
	JSON         bool
	NoColor      bool
}

// DefaultURL is the loopback address the standalone service binds to.
const DefaultURL = "http://127.0.0.1:8080"

// TokenFromEnv returns the bearer token from AITHER_TOKEN, if set.
func TokenFromEnv() string {
	return os.Getenv("AITHER_TOKEN")
}

// ScopedTokenFromEnv returns the token for one scope from
// AITHER_<SCOPE>_TOKEN, for example AITHER_ADMIN_TOKEN.
func ScopedTokenFromEnv(scope string) string {
	return os.Getenv("AITHER_" + scope + "_TOKEN")
}
