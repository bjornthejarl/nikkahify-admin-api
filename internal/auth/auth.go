package auth

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/coreos/go-oidc/v3/oidc"
	"github.com/gin-gonic/gin"
)

const claimsContextKey = "authClaims"

type Claims struct {
	Subject string
	Email   string
	Roles   []string
	Raw     map[string]any
}

type Middleware struct {
	verifier *oidc.IDTokenVerifier
}

func NewMiddleware(ctx context.Context, issuer, audience string) (*Middleware, error) {
	provider, err := oidc.NewProvider(ctx, issuer)
	if err != nil {
		return nil, err
	}

	verifierCfg := &oidc.Config{}
	if audience == "" {
		verifierCfg.SkipClientIDCheck = true
	} else {
		verifierCfg.ClientID = audience
	}

	return &Middleware{verifier: provider.Verifier(verifierCfg)}, nil
}

func (m *Middleware) RequireAuth() gin.HandlerFunc {
	return func(c *gin.Context) {
		tokenString, err := extractBearerToken(c.GetHeader("Authorization"))
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "missing or invalid bearer token"})
			return
		}

		idToken, err := m.verifier.Verify(c.Request.Context(), tokenString)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token"})
			return
		}

		claims := map[string]any{}
		if err := idToken.Claims(&claims); err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "invalid token claims"})
			return
		}

		parsed := &Claims{
			Subject: asString(claims["sub"]),
			Email:   asString(claims["email"]),
			Roles:   extractRoles(claims),
			Raw:     claims,
		}
		if parsed.Subject == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "token subject missing"})
			return
		}

		c.Set(claimsContextKey, parsed)
		c.Next()
	}
}

func RequireRoles(allowedRoles ...string) gin.HandlerFunc {
	allowed := map[string]struct{}{}
	for _, role := range allowedRoles {
		norm := normalizeRole(role)
		if norm != "" {
			allowed[norm] = struct{}{}
		}
	}

	return func(c *gin.Context) {
		claims, ok := ClaimsFromContext(c)
		if !ok || claims == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "unauthenticated"})
			return
		}

		for _, role := range claims.Roles {
			if _, exists := allowed[normalizeRole(role)]; exists {
				c.Next()
				return
			}
		}

		c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"error": "insufficient role"})
	}
}

func ClaimsFromContext(c *gin.Context) (*Claims, bool) {
	value, exists := c.Get(claimsContextKey)
	if !exists {
		return nil, false
	}
	claims, ok := value.(*Claims)
	return claims, ok
}

func extractBearerToken(header string) (string, error) {
	if strings.TrimSpace(header) == "" {
		return "", errors.New("authorization header missing")
	}
	parts := strings.SplitN(strings.TrimSpace(header), " ", 2)
	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", errors.New("invalid auth header")
	}
	token := strings.TrimSpace(parts[1])
	if token == "" {
		return "", errors.New("empty bearer token")
	}
	return token, nil
}

func extractRoles(claims map[string]any) []string {
	seen := map[string]struct{}{}

	appendRoles := func(values []string) {
		for _, role := range values {
			norm := normalizeRole(role)
			if norm == "" {
				continue
			}
			seen[norm] = struct{}{}
		}
	}

	appendRoles(parseRoleValue(claims["role"]))
	appendRoles(parseRoleValue(claims["roles"]))

	if v, ok := claims["realm_access"].(map[string]any); ok {
		appendRoles(parseRoleValue(v["roles"]))
	}

	if resourceAccess, ok := claims["resource_access"].(map[string]any); ok {
		for _, resource := range resourceAccess {
			if resourceMap, ok := resource.(map[string]any); ok {
				appendRoles(parseRoleValue(resourceMap["roles"]))
			}
		}
	}

	for key, val := range claims {
		if strings.HasSuffix(strings.ToLower(key), "/roles") {
			appendRoles(parseRoleValue(val))
		}
	}

	roles := make([]string, 0, len(seen))
	for role := range seen {
		roles = append(roles, role)
	}
	return roles
}

func parseRoleValue(value any) []string {
	switch v := value.(type) {
	case string:
		if strings.TrimSpace(v) == "" {
			return nil
		}
		return []string{v}
	case []any:
		out := make([]string, 0, len(v))
		for _, item := range v {
			if str, ok := item.(string); ok {
				out = append(out, str)
			}
		}
		return out
	case []string:
		return v
	default:
		return nil
	}
}

func asString(value any) string {
	if value == nil {
		return ""
	}
	str, ok := value.(string)
	if !ok {
		return ""
	}
	return strings.TrimSpace(str)
}

func normalizeRole(role string) string {
	return strings.ToUpper(strings.TrimSpace(role))
}
