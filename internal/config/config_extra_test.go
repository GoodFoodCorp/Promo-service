package config

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestLoadRequiredVariables(t *testing.T) {
	full := map[string]string{"DATABASE_URL": "postgres://x", "JWT_SECRET": "s", "SERVICE_API_KEY": "k"}
	for missing := range full {
		t.Run("missing "+missing, func(t *testing.T) {
			for k, v := range full {
				t.Setenv(k, v)
			}
			t.Setenv(missing, "")
			_, err := Load()
			require.Error(t, err)
			assert.Contains(t, err.Error(), missing)
		})
	}
}

func TestLoadDefaultsAndOverrides(t *testing.T) {
	t.Setenv("DATABASE_URL", "postgres://x")
	t.Setenv("JWT_SECRET", "s")
	t.Setenv("SERVICE_API_KEY", "k")
	t.Setenv("PORT", "")
	t.Setenv("JWT_ISSUER", "")
	t.Setenv("JWT_AUDIENCE", "")
	t.Setenv("LOG_LEVEL", "")
	cfg, err := Load()
	require.NoError(t, err)
	assert.Equal(t, "8092", cfg.Port)
	assert.Equal(t, "goodfood-auth", cfg.JWTIssuer)
	assert.Equal(t, "goodfood-api", cfg.JWTAudience)
	assert.Equal(t, "info", cfg.LogLevel)

	t.Setenv("PORT", "9000")
	cfg, err = Load()
	require.NoError(t, err)
	assert.Equal(t, "9000", cfg.Port)
}
