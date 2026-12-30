package middleware

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"strings"
	"time"

	"github.com/gin-gonic/gin"
	jwt "github.com/golang-jwt/jwt/v5"
	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/tu-org/embolsadora-api/internal/api/usecases"
	"github.com/tu-org/embolsadora-api/internal/domain"
	"github.com/tu-org/embolsadora-api/internal/platform"
	"github.com/tu-org/embolsadora-api/internal/platform/apporigin"
	"github.com/tu-org/embolsadora-api/internal/security"
	"github.com/tu-org/embolsadora-api/internal/telemetry"
	"go.uber.org/zap"
)

// Log is the package-level Zap logger. Defaults to a no-op logger; call
// SetLogger during application startup (before any middleware runs) to wire
// in a real one.
var Log *zap.Logger = zap.NewNop()

// SetLogger replaces the package-level logger. A nil argument is ignored so
// callers can't accidentally silence logging by passing an uninitialized
// logger.
func SetLogger(l *zap.Logger) {
	if l == nil {
		return
	}
	Log = l
}

// JWTAuth validates the Supabase JWT, auto-provisions the user on first login,
// and injects supabase sub + domain.User into the request context.
// Pass an InvitationActivator to activate pending invitations on first login (nil = disabled).
func JWTAuth(verifier security.Verifier, authUC *usecases.AuthUsecase, activator usecases.InvitationActivator) gin.HandlerFunc {
	return func(c *gin.Context) {
		authHeader := c.GetHeader("Authorization")
		if authHeader == "" || !strings.HasPrefix(authHeader, "Bearer ") {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "error": "No autorizado"})
			return
		}
		tokenString := strings.TrimPrefix(authHeader, "Bearer ")

		token, err := verifier.Verify(tokenString)
		if err != nil {
			if errors.Is(err, security.ErrJWKSUnavailable) {
				Log.Error("JWKS endpoint unavailable", zap.String("endpoint", c.Request.URL.Path), zap.Error(err))
				c.AbortWithStatusJSON(http.StatusServiceUnavailable, gin.H{"success": false, "error": "auth service unavailable"})
				return
			}
			Log.Warn("invalid JWT token", zap.String("endpoint", c.Request.URL.Path), zap.Error(err))
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "error": "No autorizado"})
			return
		}

		claims, ok := token.Claims.(jwt.MapClaims)
		if !ok {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "error": "No autorizado"})
			return
		}

		sub, _ := claims["sub"].(string)
		email, _ := claims["email"].(string)

		if sub == "" {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "error": "No autorizado"})
			return
		}

		// Inject Supabase sub and email into context
		ctx := platform.WithSupabaseSub(c.Request.Context(), sub)
		ctx = platform.WithUserEmail(ctx, email)

		// Auto-provision user (idempotent upsert)
		user, err := authUC.ProvisionUser(ctx, sub, email)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"success": false, "error": "provisioning failed"})
			return
		}

		// Status check: deleted, revoked or disabled accounts are rejected. Se mira
		// en cada request, así que la baja corta el acceso sin esperar a que venza
		// el token. ProvisionUser no revive la cuenta: su upsert no toca deleted_at.
		if user.DeletedAt != nil || user.Status == domain.UserStatusRevoked || user.Status == domain.UserStatusDisabled {
			Log.Warn("account suspended",
				zap.String("supabase_user_id", sub),
				zap.String("status", string(user.Status)),
				zap.Bool("deleted", user.DeletedAt != nil),
				zap.String("endpoint", c.Request.URL.Path),
			)
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "error": "account suspended"})
			return
		}

		// Inject user ID (UUID) for backward compatibility
		if id, err := uuid.Parse(user.ID); err == nil {
			ctx = platform.WithUserID(ctx, id)
		}

		// Activate pending invitations on first logins: creates the
		// user_tenant_roles membership for each pending invitation of this email
		// and flips the user to active. Only attempted while the user is still
		// 'invited' so it costs no extra queries on regular requests.
		if activator != nil && user.Status == domain.UserStatusInvited && email != "" {
			if err := activator.ActivatePendingInvitations(ctx, email, user.ID); err != nil {
				Log.Error("failed to activate pending invitations",
					zap.String("user_id", user.ID),
					zap.Error(err),
				)
				c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"success": false, "error": "activation failed"})
				return
			} else if refreshed, err := authUC.ProvisionUser(ctx, sub, email); err != nil {
				// The activation committed; this request just keeps the stale
				// 'invited' status in context. Log so it doesn't fail silently.
				Log.Warn("failed to refresh user after invitation activation",
					zap.String("user_id", user.ID),
					zap.Error(err),
				)
			} else {
				// Re-read so downstream middleware sees the post-activation status.
				user = refreshed
			}
		}

		// Store provisioned user in context for downstream middleware and handlers
		ctx = platform.WithDomainUser(ctx, user)
		c.Request = c.Request.WithContext(ctx)

		c.Next()
	}
}

// TenantFromHeader reads X-Tenant-ID header and validates the user's active membership.
// Skipped for paths that don't require a tenant (GET /api/v1/me, POST /api/v1/auth/change-password).
func TenantFromHeader(db *pgxpool.Pool) gin.HandlerFunc {
	return func(c *gin.Context) {
		// Paths that do not require X-Tenant-ID
		if isExemptFromTenant(c.FullPath()) {
			c.Next()
			return
		}

		tenantID := c.GetHeader("X-Tenant-ID")
		if tenantID == "" {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "error": "missing X-Tenant-ID header"})
			return
		}
		parsedTenantID, err := uuid.Parse(tenantID)
		if err != nil {
			c.AbortWithStatusJSON(http.StatusBadRequest, gin.H{"success": false, "error": "X-Tenant-ID must be a valid UUID"})
			return
		}
		// Canonicalizar a minusculas aca, no dejar el header crudo del cliente
		// (I1): Postgres compara uuid sin importar el case, pero los $match de
		// Mongo en repo/mongo/metrics son byte-exactos contra un tenantId
		// siempre en minusculas -- sin esto, cualquier consumidor que use
		// platform.TenantID(ctx) para un match exacto (no solo dashboards)
		// pisa el mismo bug con un X-Tenant-ID en mayusculas.
		tenantID = parsedTenantID.String()

		// Validate user has an active role in this tenant
		user, ok := platform.DomainUser(c.Request.Context()).(*domain.User)
		if !ok || user == nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"success": false, "error": "unauthenticated"})
			return
		}

		// Validate membership and load role in a single query. The tenants JOIN
		// upgrades `admin` memberships in the platform tenant to the effective
		// role `platform_admin` (adds tenants:write — see security/rbac.go).
		var roleID string
		var isPlatformTenant bool
		var tenantIsActive bool
		err = db.QueryRow(c.Request.Context(),
			`SELECT utr.role_id, t.is_platform_tenant, COALESCE(t.is_active, TRUE)
			 FROM user_tenant_roles utr
			 JOIN tenants t ON t.id = utr.tenant_id
			 WHERE utr.user_id = $1 AND utr.tenant_id = $2 AND utr.status = 'active'
			 LIMIT 1`,
			user.ID, tenantID).Scan(&roleID, &isPlatformTenant, &tenantIsActive)
		if err != nil {
			// Cross-tenant fallback: platform operators (global roles or admins of
			// the platform tenant) may act on any existing tenant even without a
			// direct membership row in it. See docs/adr/CLOUD-ADR-015-plataforma-cross-tenant.md.
			roleID, err = resolvePlatformOperator(c.Request.Context(), db, user.ID, tenantID)
			if err != nil {
				Log.Warn("tenant access denied",
					zap.String("user_id", user.ID),
					zap.String("tenant_id", tenantID),
					zap.String("endpoint", c.Request.URL.Path),
					zap.Error(err),
				)
				if errors.Is(err, errTargetTenantNotFound) {
					c.AbortWithStatusJSON(http.StatusNotFound, gin.H{"success": false, "error": "tenant not found"})
					return
				}
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "error": "tenant access denied"})
				return
			}
			auditCrossTenantGrant(c, user.ID, roleID, tenantID)
		} else if !tenantIsActive && !isPlatformTenant {
			// Cliente suspendido (`tenants.is_active = false`). Hasta la
			// CLOUD-ADR-020 el campo se guardaba y no se leía nunca: la interfaz
			// mostraba «Inactivo» y sus usuarios seguian operando igual.
			//
			// Un operador de plataforma NO queda afuera, y no es una excepcion
			// por comodidad: si lo bloqueara, suspender seria irreversible
			// —nadie podria volver a poner is_active en true— y la suspension
			// dejaria de ser una medida reversible para volverse una baja de
			// hecho. El tenant plataforma se excluye por la misma razon.
			platformRoleID, platformErr := resolvePlatformOperator(c.Request.Context(), db, user.ID, tenantID)
			if platformErr != nil {
				Log.Warn("tenant suspended",
					zap.String("user_id", user.ID),
					zap.String("tenant_id", tenantID),
					zap.String("endpoint", c.Request.URL.Path),
				)
				c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "error": "tenant suspended"})
				return
			}
			roleID = platformRoleID
			auditCrossTenantGrant(c, user.ID, roleID, tenantID)
		} else {
			roleID = security.EffectiveRole(roleID, isPlatformTenant)
		}

		permissions, isGlobal, err := loadRolePermissions(c.Request.Context(), db, roleID)
		if err != nil {
			Log.Error("failed to load role permissions",
				zap.String("role_id", roleID),
				zap.String("user_id", user.ID),
				zap.Error(err),
			)
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{"success": false, "error": "internal error"})
			return
		}

		ctx := platform.WithTenantID(c.Request.Context(), tenantID)
		ctx = security.WithRoleContext(ctx, security.RoleContext{
			Name:        roleID,
			Permissions: permissions,
			IsGlobal:    isGlobal,
		})
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// auditCrossTenantGrant deja rastro de un acceso cross-tenant concedido: un
// operador de plataforma que opera sobre un tenant del que no es miembro
// (CLOUD-ADR-015). Antes solo se logueaban las denegaciones, así que no había
// forma de reconstruir quién operó sobre qué tenant. Lo llaman los dos
// middlewares que resuelven el tenant (por header y por path).
func auditCrossTenantGrant(c *gin.Context, userID, effectiveRole, targetTenantID string) {
	telemetry.AuthCrossTenantGrantsTotal.WithLabelValues(effectiveRole).Inc()
	Log.Info("cross-tenant access granted",
		zap.String("user_id", userID),
		zap.String("role", effectiveRole),
		zap.String("target_tenant_id", targetTenantID),
		zap.String("method", c.Request.Method),
		zap.String("path", c.Request.URL.Path),
		zap.String("request_id", c.Writer.Header().Get("X-Request-ID")),
	)
}

// errTargetTenantNotFound signals that the X-Tenant-ID targets a nonexistent
// tenant; TenantFromHeader maps it to 404 instead of the generic 403.
var errTargetTenantNotFound = errors.New("target tenant not found")

// resolvePlatformOperator returns the effective role for a user acting on a tenant
// they have no direct membership in. Allowed only for members of the platform
// tenant with a global role (super_admin, tenant_manager) or role admin
// (upgraded to platform_admin), and only when the target tenant exists.
func resolvePlatformOperator(ctx context.Context, db *pgxpool.Pool, userID, targetTenantID string) (string, error) {
	var roleID string
	var isGlobal bool
	err := db.QueryRow(ctx,
		`SELECT utr.role_id, r.is_global
		 FROM user_tenant_roles utr
		 JOIN tenants t ON t.id = utr.tenant_id AND t.is_platform_tenant
		 JOIN roles r ON r.id = utr.role_id AND r.deleted_at IS NULL
		 WHERE utr.user_id = $1 AND utr.status = 'active'
		   AND (r.is_global OR utr.role_id = 'admin')
		 LIMIT 1`,
		userID, // $1
	).Scan(&roleID, &isGlobal)
	if err != nil {
		return "", err
	}

	var targetExists bool
	if err := db.QueryRow(ctx,
		`SELECT EXISTS(SELECT 1 FROM tenants WHERE id = $1)`,
		targetTenantID,
	).Scan(&targetExists); err != nil {
		return "", err
	}
	if !targetExists {
		return "", fmt.Errorf("%w: %q", errTargetTenantNotFound, targetTenantID)
	}

	if !isGlobal {
		// El WHERE de la query (línea 221) solo deja pasar filas con
		// is_global=true o role_id='admin'; acá isGlobal es false, así que
		// roleID es necesariamente "admin". El JOIN de la línea 218 exige
		// t.is_platform_tenant, así que esa membresía es necesariamente del
		// tenant plataforma: isPlatformTenant=true es seguro, no una
		// suposición — se apoya en la query, no en el valor de roleID.
		return security.EffectiveRole(roleID, true), nil
	}
	// roleID es un rol global (super_admin o tenant_manager): EffectiveRole es
	// identidad en este caso, pero se enruta por la misma función para que
	// exista una única definición de la regla de ascenso, en vez de codificar
	// acá un segundo "no cambia" que podría divergir si la regla cambia.
	return security.EffectiveRole(roleID, true), nil
}

// loadRolePermissions fetches the DB-backed permission catalog (perm_*) and
// cross-tenant flag for a resolved role id (already passed through
// security.EffectiveRole). Called once per request by TenantFromHeader.
func loadRolePermissions(ctx context.Context, db *pgxpool.Pool, roleID string) ([]string, bool, error) {
	var permissions []string
	var isGlobal bool
	err := db.QueryRow(ctx,
		`SELECT ARRAY(SELECT jsonb_array_elements_text(permissions)), is_global
		 FROM roles
		 WHERE id = $1 AND deleted_at IS NULL`,
		roleID,
	).Scan(&permissions, &isGlobal)
	if err != nil {
		return nil, false, fmt.Errorf("role %q not found in roles table: %w", roleID, err)
	}
	return permissions, isGlobal, nil
}

// PasswordChangeGuard blocks requests when user must change their password.
// Exempt paths: GET /api/v1/me and POST /api/v1/auth/change-password.
func PasswordChangeGuard() gin.HandlerFunc {
	return func(c *gin.Context) {
		if isExemptFromPasswordGuard(c.FullPath()) {
			c.Next()
			return
		}

		user, ok := platform.DomainUser(c.Request.Context()).(*domain.User)
		if ok && user != nil && user.PasswordChangeRequired {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "error": "password_change_required"})
			return
		}
		c.Next()
	}
}

// RBACCheck returns a middleware that enforces the given permission.
func RBACCheck(perm string) gin.HandlerFunc {
	return func(c *gin.Context) {
		if err := security.Can(c.Request.Context(), perm); err != nil {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{"success": false, "error": "forbidden"})
			return
		}
		c.Next()
	}
}

// requestIDKey is the context key for the request ID.
type requestIDKey struct{}

// RequestID injects a unique request ID into the response header and request context.
func RequestID() gin.HandlerFunc {
	return func(c *gin.Context) {
		id := uuid.New().String()
		c.Header("X-Request-ID", id)
		ctx := c.Request.Context()
		ctx = context.WithValue(ctx, requestIDKey{}, id)
		c.Request = c.Request.WithContext(ctx)
		c.Next()
	}
}

// RequestIDFromContext extracts the request ID from context.
func RequestIDFromContext(ctx context.Context) string {
	if v, ok := ctx.Value(requestIDKey{}).(string); ok {
		return v
	}
	return ""
}

// Logger logs basic request info after the handler completes using Zap.
func Logger() gin.HandlerFunc {
	return func(c *gin.Context) {
		start := time.Now()
		c.Next()
		Log.Info("request",
			zap.String("method", c.Request.Method),
			zap.String("path", c.Request.URL.Path),
			zap.Int("status", c.Writer.Status()),
			zap.Duration("latency", time.Since(start)),
			zap.String("request_id", c.Writer.Header().Get("X-Request-ID")),
		)
	}
}

// CORS sets permissive CORS headers for the API.
// TODO(deuda-tecnica): reemplazar "*" por una whitelist de orígenes leída desde config
// (CORS_ALLOWED_ORIGINS env var, separada por comas). El "*" es aceptable en desarrollo
// pero debe restringirse antes de ir a producción para prevenir CSRF.
func CORS() gin.HandlerFunc {
	return func(c *gin.Context) {
		c.Header("Access-Control-Allow-Origin", "*")
		c.Header("Access-Control-Allow-Methods", "GET,POST,PUT,PATCH,DELETE,OPTIONS")
		c.Header("Access-Control-Allow-Headers", "Authorization,Content-Type,X-Tenant-ID,X-Request-ID,X-App-Base-URL")
		if c.Request.Method == http.MethodOptions {
			c.AbortWithStatus(http.StatusNoContent)
			return
		}
		c.Next()
	}
}

var exemptFromTenant = []string{
	"/api/v1/me",
	"/api/v1/auth/change-password",
}

func isExemptFromTenant(path string) bool {
	return slices.Contains(exemptFromTenant, path)
}

func isExemptFromPasswordGuard(path string) bool {
	return path == "/api/v1/me" || path == "/api/v1/auth/change-password"
}

// AppBaseURLFromHeader resuelve el origin del frontend que origino este request
// a partir del header X-App-Base-URL, validado contra el allow-list, y lo deja
// en el contexto. Un valor ausente o rechazado cae al default configurado: un
// mail con la URL de fallback vale mas que una invitacion que nunca se manda.
func AppBaseURLFromHeader(allow apporigin.AllowList, fallback string) gin.HandlerFunc {
	return func(c *gin.Context) {
		candidate := c.GetHeader("X-App-Base-URL")
		resolved, ok := allow.Resolve(candidate, fallback)
		if !ok && candidate != "" {
			Log.Warn("X-App-Base-URL rechazado, usando fallback",
				zap.String("candidate", candidate),
				zap.String("fallback", fallback),
				zap.String("endpoint", c.Request.URL.Path),
			)
		}
		c.Request = c.Request.WithContext(platform.WithAppBaseURL(c.Request.Context(), resolved))
		c.Next()
	}
}
