// Package config holds CLI connection settings. The CLI is read-only:
// it observes a running Aither service and never writes configuration.
package config

import "os"

// Config is the resolved connection configuration for one invocation.
type Config struct {
	URL     string
	Token   string
	Plain   bool
	JSON    bool
	NoColor bool
}

// DefaultURL is the loopback address the standalone service binds to.
const DefaultURL = "http://127.0.0.1:8080"

// TokenFromEnv returns the bearer token from AITHER_TOKEN, if set.
func TokenFromEnv() string {
	return os.Getenv("AITHER_TOKEN")
}
