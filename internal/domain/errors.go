package domain

import "errors"

// TODO: Define domain-specific error types and sentinel errors.

// ErrForbidden is returned when the operation lacks a tenant in context or violates tenant access rules.
var ErrForbidden = errors.New("forbidden")

// ErrNotFound is returned when a requested resource does not exist.
var ErrNotFound = errors.New("not found")

// ErrUserAlreadyHasActiveRole is returned when a user already has an active role in a tenant.
//
//nolint:staticcheck // texto expuesto tal cual en la respuesta HTTP (err.Error()); no cambiar el wording sin coordinar con el frontend.
var ErrUserAlreadyHasActiveRole = errors.New("User already has an active role in this tenant. Use PUT to update.")

// ErrCannotChangeOwnRole is returned when a user tries to change the role of
// their own assignment (issue #107: it was the step that let a tenant admin
// move into a custom role with permissions they did not hold).
var ErrCannotChangeOwnRole = errors.New("no se puede cambiar el rol de la propia asignación")

// ErrAssignmentNotFound is returned when a user-role assignment does not exist.
var ErrAssignmentNotFound = errors.New("user-role assignment not found")

// ErrLastTenantAdmin is returned when an operation would leave a tenant without
// any active administrator. El texto llega tal cual a la pantalla.
var ErrLastTenantAdmin = errors.New("Es el único administrador activo del cliente. Asigná otro administrador antes de continuar.") //nolint:staticcheck // mensaje para el usuario final

// ErrInvalidRoleID is returned when the provided role_id does not exist in the roles table.
var ErrInvalidRoleID = errors.New("invalid roleId: role does not exist")

// ErrInvalidUserID is returned when the provided user_id does not exist in the users table.
var ErrInvalidUserID = errors.New("invalid userId: user does not exist")

// ErrRoleNotAllowedForTenant is returned when trying to assign a platform-only role
// (roles.is_global = TRUE, e.g. super_admin, tenant_manager) within a tenant that is
// not the MRG platform tenant (tenants.is_platform_tenant = TRUE).
var ErrRoleNotAllowedForTenant = errors.New("this role is reserved for the platform tenant and cannot be assigned here")

// ErrAccountSuspended is returned when a user's account has been revoked or disabled.
var ErrAccountSuspended = errors.New("account suspended")

// ErrPasswordChangeRequired is returned when the user must change their password before proceeding.
var ErrPasswordChangeRequired = errors.New("password_change_required")

// ErrInvitationAlreadyPending is returned when a pending invitation already exists for this email+tenant.
var ErrInvitationAlreadyPending = errors.New("invitation already pending for this email")

// ErrInvitationRateLimitExceeded is returned when the invitation rate limit per tenant per hour is exceeded.
var ErrInvitationRateLimitExceeded = errors.New("invitation rate limit exceeded")

// ErrInvitationNotPending is returned when the invitation is not in pending status.
var ErrInvitationNotPending = errors.New("invitation is not in pending status")
