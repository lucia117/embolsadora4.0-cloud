package user_roles

import (
	"context"
	"errors"
	"slices"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"
	"github.com/tu-org/embolsadora-api/internal/domain"
)

// adminRoleIDs son los roles que cuentan como administrador de un tenant:
// cliente_admin en un cliente, y el resto en el tenant plataforma. Un rol custom
// con permiso de usuarios no cuenta: su dueño puede perder ese permiso en
// cualquier momento con una edición del rol.
var adminRoleIDs = []string{"cliente_admin", "admin", "platform_admin", "super_admin"}

// EnsureNotLastAdmin devuelve domain.ErrLastTenantAdmin si userID es el único
// administrador activo de tenantID. Corre dentro de la transacción de la mutación
// que le va a sacar el rol o el acceso: primero bloquea la fila del tenant, así dos
// bajas simultáneas se serializan y la segunda cuenta los administradores después
// de la primera. FOR NO KEY UPDATE no frena los INSERT que referencian al tenant.
func EnsureNotLastAdmin(ctx context.Context, tx pgx.Tx, tenantID, userID string) error {
	if _, err := tx.Exec(ctx, `SELECT 1 FROM tenants WHERE id = $1 FOR NO KEY UPDATE`, tenantID); err != nil {
		return err
	}

	var isAdmin, othersExist bool
	err := tx.QueryRow(ctx, `
		SELECT COALESCE(BOOL_OR(utr.user_id = $2), FALSE), COALESCE(BOOL_OR(utr.user_id <> $2), FALSE)
		FROM user_tenant_roles utr
		JOIN users u ON u.id = utr.user_id
		WHERE utr.tenant_id = $1
		  AND utr.status = 'active'
		  AND utr.role_id = ANY($3)
		  AND u.deleted_at IS NULL
		  AND u.status NOT IN ('revoked', 'disabled')
	`, tenantID, userID, adminRoleIDs).Scan(&isAdmin, &othersExist)
	if err != nil {
		return err
	}
	if isAdmin && !othersExist {
		return domain.ErrLastTenantAdmin
	}
	return nil
}

// guardAssignment aplica EnsureNotLastAdmin al dueño de la asignación id. Una
// asignación que no existe o que no está activa no tiene nada que proteger: la
// mutación que sigue decide qué responder.
func guardAssignment(ctx context.Context, tx pgx.Tx, id, tenantID uuid.UUID) error {
	var userID string
	err := tx.QueryRow(ctx,
		`SELECT user_id FROM user_tenant_roles WHERE id = $1 AND tenant_id = $2 AND status = 'active'`,
		id, tenantID,
	).Scan(&userID)
	if errors.Is(err, pgx.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	return EnsureNotLastAdmin(ctx, tx, tenantID.String(), userID)
}

func isAdminRole(roleID *string) bool {
	return roleID != nil && slices.Contains(adminRoleIDs, *roleID)
}
