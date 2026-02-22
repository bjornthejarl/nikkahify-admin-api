package config

import (
	"fmt"
	"os"
	"strconv"
)

type Config struct {
	ServiceName     string
	Port            string
	Environment     string
	DatabaseURL     string
	KeycloakBaseURL string
	KeycloakRealm   string

	AuthEnabled bool
	JWTIssuer   string
	JWTAudience string
}

func Load() (*Config, error) {
	baseURL := getEnv("KEYCLOAK_BASE_URL", "")
	realm := getEnv("KEYCLOAK_REALM", "nikkahify-admin")

	defaultIssuer := ""
	if baseURL != "" && realm != "" {
		defaultIssuer = baseURL + "/realms/" + realm
	}

	cfg := &Config{
		ServiceName:     getEnv("SERVICE_NAME", "nikkahify-admin-api"),
		Port:            getEnv("PORT", "8081"),
		Environment:     getEnv("APP_ENV", "development"),
		DatabaseURL:     getEnv("DATABASE_URL", ""),
		KeycloakBaseURL: baseURL,
		KeycloakRealm:   realm,
		AuthEnabled:     getEnvBool("AUTH_ENABLED", true),
		JWTIssuer:       getEnv("JWT_ISSUER", defaultIssuer),
		JWTAudience:     getEnv("JWT_AUDIENCE", "admin-api"),
	}
	if cfg.DatabaseURL == "" {
		return nil, fmt.Errorf("DATABASE_URL is required")
	}
	if cfg.AuthEnabled && cfg.JWTIssuer == "" {
		return nil, fmt.Errorf("JWT_ISSUER is required when AUTH_ENABLED=true")
	}
	return cfg, nil
}

func getEnv(key, fallback string) string {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	return v
}

func getEnvBool(key string, fallback bool) bool {
	v := os.Getenv(key)
	if v == "" {
		return fallback
	}
	parsed, err := strconv.ParseBool(v)
	if err != nil {
		return fallback
	}
	return parsed
}
