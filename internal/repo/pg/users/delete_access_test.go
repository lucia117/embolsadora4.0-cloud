package users_test

import (
	"context"
	"sync"
	"testing"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgxpool"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	appUsers "github.com/tu-org/embolsadora-api/internal/app/users"
	"github.com/tu-org/embolsadora-api/internal/domain"
	domainUsers "github.com/tu-org/embolsadora-api/internal/domain/users"
	rolesRepo "github.com/tu-org/embolsadora-api/internal/repo/pg/roles"
	userRolesRepo "github.com/tu-org/embolsadora-api/internal/repo/pg/user_roles"
	usersRepo "github.com/tu-org/embolsadora-api/internal/repo/pg/users"
)

func newUsersService(pool *pgxpool.Pool) *appUsers.Service {
	return appUsers.NewService(usersRepo.NewPostgresRepository(pool), userRolesRepo.NewUserRoleRepository(pool),
		rolesRepo.NewPostgresRepository(pool), zap.NewNop())
}

func addMembership(t *testing.T, pool *pgxpool.Pool, userID, tenantID, roleID, status string) string {
	t.Helper()
	id := uuid.New().String()
	_, err := pool.Exec(context.Background(),
		`INSERT INTO user_tenant_roles (id, user_id, tenant_id, role_id, status, assigned_at)
		 VALUES ($1, $2, $3, $4, $5, NOW() - INTERVAL '1 day')`, id, userID, tenantID, roleID, status)
	require.NoError(t, err)
	t.Cleanup(func() {
		_, _ = pool.Exec(context.Background(), `DELETE FROM user_tenant_roles WHERE id = $1`, id)
	})
	return id
}

func membershipStatus(t *testing.T, pool *pgxpool.Pool, userID, tenantID string) string {
	t.Helper()
	var s string
	require.NoError(t, pool.QueryRow(context.Background(),
		`SELECT status FROM user_tenant_roles WHERE user_id = $1 AND tenant_id = $2`, userID, tenantID).Scan(&s))
	return s
}

// Un login nuevo con la misma cuenta de Supabase pasa por UpsertBySupabaseID: tiene
// que seguir devolviendo la cuenta como eliminada, no revivirla.
func TestDelete_RevocaMembresiaYElLoginNoReviveLaCuenta(t *testing.T) {
	pool := poolOrSkip(t)
	ctx := context.Background()
	tenant := seedTenant(t, pool)
	user := seedUserInTenant(t, pool, tenant)
	sub := "sub-" + user
	_, err := pool.Exec(ctx, `UPDATE users SET supabase_user_id = $1 WHERE id = $2`, sub, user)
	require.NoError(t, err)

	require.NoError(t, newUsersService(pool).DeleteUser(ctx, tenant, user, dummyCallerID, false, false))
	require.Equal(t, "revoked", membershipStatus(t, pool, user, tenant))

	u, err := usersRepo.NewUserRepository(pool).UpsertBySupabaseID(ctx, sub, user+"@xtenant.local")
	require.NoError(t, err)
	require.Equal(t, user, u.ID)
	require.NotNil(t, u.DeletedAt)
}

func TestDelete_ConservaLaCuentaSiPerteneceAOtroTenant(t *testing.T) {
	pool := poolOrSkip(t)
	ctx := context.Background()
	tenantA, tenantB := seedTenant(t, pool), seedTenant(t, pool)
	user := seedUserInTenant(t, pool, tenantA)
	addMembership(t, pool, user, tenantB, "cliente_operario", "active")
	_, err := pool.Exec(ctx, `UPDATE users SET tenant_id = $1 WHERE id = $2`, tenantA, user)
	require.NoError(t, err)
	svc := newUsersService(pool)

	require.NoError(t, svc.DeleteUser(ctx, tenantA, user, dummyCallerID, false, false))
	require.Equal(t, "revoked", membershipStatus(t, pool, user, tenantA))
	require.Equal(t, "active", membershipStatus(t, pool, user, tenantB))

	_, err = svc.GetUser(ctx, tenantA, user, false, false)
	require.ErrorIs(t, err, domainUsers.ErrNotFound, "ya no se ve desde el tenant que lo dio de baja")
	_, err = svc.GetUser(ctx, tenantB, user, false, false)
	require.NoError(t, err, "sigue siendo usuario del otro tenant")

	require.NoError(t, svc.DeleteUser(ctx, tenantB, user, dummyCallerID, false, false))
	_, err = svc.GetUser(ctx, tenantB, user, true, true)
	require.ErrorIs(t, err, domainUsers.ErrNotFound, "sin más tenants, la cuenta queda eliminada")
}

func TestUltimoAdministrador(t *testing.T) {
	pool := poolOrSkip(t)
	ctx := context.Background()
	svc := newUsersService(pool)
	roles := userRolesRepo.NewUserRoleRepository(pool)

	tenant := seedTenant(t, pool)
	admin := seedUserWithRole(t, pool, tenant, "cliente_admin")
	seedUserInTenant(t, pool, tenant)
	// No cuentan como reemplazo: uno suspendido y uno con la cuenta eliminada.
	suspendido := seedUserInTenant(t, pool, seedTenant(t, pool))
	addMembership(t, pool, suspendido, tenant, "cliente_admin", "suspended")
	eliminado := seedUserWithRole(t, pool, tenant, "cliente_admin")
	_, err := pool.Exec(ctx, `UPDATE users SET deleted_at = NOW() WHERE id = $1`, eliminado)
	require.NoError(t, err)

	var utrID uuid.UUID
	require.NoError(t, pool.QueryRow(ctx,
		`SELECT id FROM user_tenant_roles WHERE user_id = $1 AND tenant_id = $2`, admin, tenant).Scan(&utrID))
	tenantUUID := uuid.MustParse(tenant)
	operario, clienteAdmin := "cliente_operario", "cliente_admin"

	require.ErrorIs(t, svc.DeleteUser(ctx, tenant, admin, dummyCallerID, false, false), domain.ErrLastTenantAdmin)
	_, err = svc.UpdateUserStatus(ctx, tenant, admin, dummyCallerID, "suspended", false, false)
	require.ErrorIs(t, err, domain.ErrLastTenantAdmin)
	_, err = roles.Revoke(ctx, utrID, tenantUUID, false)
	require.ErrorIs(t, err, domain.ErrLastTenantAdmin)
	_, err = roles.Update(ctx, &domain.UserTenantRole{ID: utrID, TenantID: tenantUUID, RoleID: &operario}, false)
	require.ErrorIs(t, err, domain.ErrLastTenantAdmin)
	require.Equal(t, "active", membershipStatus(t, pool, admin, tenant))

	_, err = roles.Update(ctx, &domain.UserTenantRole{ID: utrID, TenantID: tenantUUID, RoleID: &clienteAdmin}, false)
	require.NoError(t, err, "seguir siendo administrador no deja al tenant sin uno")

	seedUserWithRole(t, pool, tenant, "cliente_admin")
	require.NoError(t, svc.DeleteUser(ctx, tenant, admin, dummyCallerID, false, false))
}

// Dos administradores que se eliminan entre sí a la vez: uno de los dos queda.
func TestUltimoAdministrador_BajasSimultaneas(t *testing.T) {
	pool := poolOrSkip(t)
	ctx := context.Background()
	svc := newUsersService(pool)
	for range 10 {
		tenant := seedTenant(t, pool)
		ids := []string{seedUserWithRole(t, pool, tenant, "cliente_admin"), seedUserWithRole(t, pool, tenant, "cliente_admin")}
		errs := make([]error, 2)
		var wg sync.WaitGroup
		for i := range ids {
			wg.Add(1)
			go func() {
				defer wg.Done()
				errs[i] = svc.DeleteUser(ctx, tenant, ids[i], ids[1-i], false, false)
			}()
		}
		wg.Wait()
		if errs[0] == nil {
			require.ErrorIs(t, errs[1], domain.ErrLastTenantAdmin)
		} else {
			require.ErrorIs(t, errs[0], domain.ErrLastTenantAdmin)
			require.NoError(t, errs[1])
		}
	}
}

func TestSuspenderYReactivar(t *testing.T) {
	pool := poolOrSkip(t)
	ctx := context.Background()
	svc := newUsersService(pool)
	tenant := seedTenant(t, pool)
	user := seedUserInTenant(t, pool, tenant)
	vieja := addMembership(t, pool, user, tenant, "cliente_admin", "revoked")

	_, err := svc.UpdateUserStatus(ctx, tenant, user, dummyCallerID, "suspended", false, false)
	require.NoError(t, err)

	list, total, err := svc.ListUsers(ctx, tenant, 100, 0, false)
	require.NoError(t, err)
	require.EqualValues(t, 1, total)
	require.Len(t, list, 1)
	require.Equal(t, "suspended", list[0].Status, "el usuario deshabilitado sigue en la lista")

	u, err := svc.UpdateUserStatus(ctx, tenant, user, dummyCallerID, "active", false, false)
	require.NoError(t, err, "tiene que poder habilitarse de nuevo")
	require.Equal(t, "active", u.Status)

	var status string
	require.NoError(t, pool.QueryRow(ctx, `SELECT status FROM user_tenant_roles WHERE id = $1`, vieja).Scan(&status))
	require.Equal(t, "revoked", status, "una asignación revocada antes no vuelve con la reactivación")
}
