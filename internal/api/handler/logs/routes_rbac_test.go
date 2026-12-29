package logs

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	appLogs "github.com/tu-org/embolsadora-api/internal/app/logs"
	"github.com/tu-org/embolsadora-api/internal/security"
)

// newRouterWithPermissions monta las rutas reales de logs con un RoleContext
// fijo. No se manda X-Tenant-ID: si la request pasa el gate de permisos, el
// handler corta en 401 antes de tocar el repo (nil), así que cualquier código
// distinto de 403 prueba que el gate la dejó pasar.
func newRouterWithPermissions(permissions ...string) *gin.Engine {
	gin.SetMode(gin.TestMode)
	r := gin.New()
	r.Use(gin.Recovery())
	r.Use(func(c *gin.Context) {
		c.Request = c.Request.WithContext(security.WithRoleContext(c.Request.Context(), security.RoleContext{
			Name:        "test_role",
			Permissions: permissions,
		}))
		c.Next()
	})
	RegisterRoutes(r.Group(""), appLogs.New(nil, zap.NewNop()))
	return r
}

func TestLogsReadRoutesRequireLogsView(t *testing.T) {
	const id = "11111111-1111-1111-1111-111111111111"
	paths := []string{
		"/logs",
		"/logs/" + id,
		"/logs/" + id + "/context",
		"/logs/export",
		"/logs/stream",
		"/logs/retention",
	}

	get := func(r *gin.Engine, path string) int {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(http.MethodGet, path, nil))
		return w.Code
	}

	for _, path := range paths {
		t.Run(path, func(t *testing.T) {
			require.Equal(t, http.StatusForbidden, get(newRouterWithPermissions("perm_dashboard"), path),
				"sin perm_logs_view debe dar 403")
			require.Equal(t, http.StatusUnauthorized, get(newRouterWithPermissions("perm_logs_view"), path),
				"con perm_logs_view debe pasar el gate y cortar por falta de X-Tenant-ID")
		})
	}
}
