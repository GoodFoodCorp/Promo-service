package config

import "testing"

func setEnv(t *testing.T, kv map[string]string) {
	t.Helper()
	for _, k := range []string{"PORT", "DATABASE_URL", "JWT_SECRET", "JWT_ISSUER", "JWT_AUDIENCE", "SERVICE_API_KEY", "LOG_LEVEL"} {
		t.Setenv(k, "")
	}
	for k, v := range kv {
		t.Setenv(k, v)
	}
}

func TestLoadAppliesDefaults(t *testing.T) {
	setEnv(t, map[string]string{"DATABASE_URL": "postgres://x", "JWT_SECRET": "s", "SERVICE_API_KEY": "k"})

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "8092" || cfg.JWTIssuer != "goodfood-auth" || cfg.JWTAudience != "goodfood-api" || cfg.LogLevel != "info" {
		t.Errorf("defaults = %+v", cfg)
	}
}

func TestLoadReadsTheEnvironment(t *testing.T) {
	setEnv(t, map[string]string{"DATABASE_URL": "postgres://x", "JWT_SECRET": "s", "SERVICE_API_KEY": "k", "PORT": "9000", "JWT_ISSUER": "iss", "JWT_AUDIENCE": "aud", "LOG_LEVEL": "debug"})

	cfg, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	if cfg.Port != "9000" || cfg.JWTIssuer != "iss" || cfg.JWTAudience != "aud" || cfg.LogLevel != "debug" || cfg.ServiceAPIKey != "k" {
		t.Errorf("cfg = %+v", cfg)
	}
}

// The service must refuse to start without its secrets rather than run open.
func TestLoadRefusesToStartWithoutASecret(t *testing.T) {
	full := map[string]string{"DATABASE_URL": "postgres://x", "JWT_SECRET": "s", "SERVICE_API_KEY": "k"}
	for _, missing := range []string{"DATABASE_URL", "JWT_SECRET", "SERVICE_API_KEY"} {
		t.Run(missing, func(t *testing.T) {
			env := map[string]string{}
			for k, v := range full {
				if k != missing {
					env[k] = v
				}
			}
			setEnv(t, env)
			if _, err := Load(); err == nil {
				t.Fatalf("Load succeeded without %s", missing)
			}
		})
	}
}
