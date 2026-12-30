package users

import (
	"context"

	"github.com/tu-org/embolsadora-api/internal/domain"
	"github.com/tu-org/embolsadora-api/internal/domain/users"
)

// Repository defines user persistence operations
type Repository interface {
	// ListByTenant retrieves paginated users belonging to a tenant (excludes soft-deleted).
	// includeGlobal=false oculta miembros con rol is_global — ver security.CanSeePlatformInternals.
	ListByTenant(ctx context.Context, tenantID string, limit, offset int, includeGlobal bool) ([]*users.User, int64, error)

	// GetByID retrieves a single user by ID (returns ErrNotFound if soft-deleted, not found u oculto).
	// crossTenant=true omite el filtro de tenant por completo (ver Hallazgo A:
	// un caller con security.IsCrossTenantRole debe poder resolver un usuario
	// de cualquier tenant, no solo el de la request). includeGlobal sigue
	// siendo un eje separado — decide si un usuario cuyo rol es is_global es
	// visible, no afecta el scoping por tenant.
	GetByID(ctx context.Context, tenantID, userID string, crossTenant, includeGlobal bool) (*users.User, error)

	// GetByIDWithRoles retrieves a user with their active role assignment.
	// crossTenant=true resuelve la membresía activa REAL del target en
	// cualquier tenant, no solo en tenantID — mismo patrón LATERAL que GetByID
	// (ver su comentario para el detalle de por qué no alcanza un simple OR $N
	// sobre un join fijo). Returns ErrNotFound if user doesn't exist, is
	// soft-deleted, or (includeGlobal=false) su rol activo es is_global.
	// The Roles field is an empty slice if no active UTR is found.
	GetByIDWithRoles(ctx context.Context, tenantID, userID string, crossTenant, includeGlobal bool) (*users.UserWithRoles, error)

	// ListPendingByTenant retrieves users with a pending UTR in the tenant.
	ListPendingByTenant(ctx context.Context, tenantID string, includeGlobal bool) ([]*users.User, error)

	// Create inserts a new user and returns it with server-generated fields
	// Returns ErrEmailTaken if email exists in same tenant
	Create(ctx context.Context, user *users.User) (*users.User, error)

	// CreateWithRole inserts a new user and an active UTR in a single transaction.
	// Returns ErrEmailTaken if email exists in the same tenant.
	// Returns domain.ErrInvalidRoleID if the role_id does not exist in the roles table.
	CreateWithRole(ctx context.Context, user *users.User, utr *domain.UserTenantRole) (*users.User, error)

	// Update modifies user fields (name, role, image only - email/tenantId immutable)
	// Returns ErrNotFound if user doesn't exist or is soft-deleted
	Update(ctx context.Context, user *users.User) (*users.User, error)

	// Delete revokes the user's memberships in the tenant and soft-deletes the
	// account (deleted_at) unless it still belongs to another tenant.
	// Returns ErrNotFound if user doesn't exist, domain.ErrLastTenantAdmin if it is
	// the tenant's only active administrator.
	Delete(ctx context.Context, tenantID, userID string) error
}
