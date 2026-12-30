package users

import (
	"errors"
	"net/http"

	"github.com/gin-gonic/gin"

	"github.com/tu-org/embolsadora-api/internal/domain"
	domainUsers "github.com/tu-org/embolsadora-api/internal/domain/users"
)

// ErrorResponse represents a standard error response
type ErrorResponse struct {
	Error   string `json:"error"`
	Message string `json:"message"`
	Status  int    `json:"status"`
}

// HandleError maps domain/application errors to HTTP responses
func HandleError(c *gin.Context, err error) {
	if err == nil {
		return
	}

	// Check for domain errors
	switch {
	case errors.Is(err, domainUsers.ErrNotFound):
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error:   "USER_NOT_FOUND",
			Message: "User not found",
			Status:  http.StatusNotFound,
		})

	case errors.Is(err, domainUsers.ErrEmailTaken):
		c.JSON(http.StatusConflict, ErrorResponse{
			Error:   "DUPLICATE_EMAIL",
			Message: "Email already exists in this tenant",
			Status:  http.StatusConflict,
		})

	case errors.Is(err, domainUsers.ErrImmutableField):
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "IMMUTABLE_FIELD",
			Message: "Field cannot be modified",
			Status:  http.StatusBadRequest,
		})

	case errors.Is(err, domainUsers.ErrValidation):
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "VALIDATION_ERROR",
			Message: err.Error(),
			Status:  http.StatusBadRequest,
		})

	case errors.Is(err, domainUsers.ErrTenantMismatch):
		c.JSON(http.StatusForbidden, ErrorResponse{
			Error:   "ACCESS_DENIED",
			Message: "User does not belong to this tenant",
			Status:  http.StatusForbidden,
		})

	case errors.Is(err, domainUsers.ErrCannotDeactivateSelf):
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "CANNOT_DEACTIVATE_SELF",
			Message: "Admin cannot deactivate their own account",
			Status:  http.StatusBadRequest,
		})

	case errors.Is(err, domainUsers.ErrCannotDeleteSelf):
		c.JSON(http.StatusConflict, ErrorResponse{
			Error:   "CANNOT_DELETE_SELF",
			Message: "No podés eliminar tu propia cuenta.",
			Status:  http.StatusConflict,
		})

	case errors.Is(err, domain.ErrLastTenantAdmin):
		c.JSON(http.StatusConflict, ErrorResponse{
			Error:   "LAST_TENANT_ADMIN",
			Message: domain.ErrLastTenantAdmin.Error(),
			Status:  http.StatusConflict,
		})

	case errors.Is(err, domainUsers.ErrInvalidStatus):
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "INVALID_STATUS",
			Message: "Status must be one of: active, inactive, suspended",
			Status:  http.StatusBadRequest,
		})

	case errors.Is(err, domain.ErrInvalidRoleID):
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "INVALID_ROLE",
			Message: "The specified role does not exist",
			Status:  http.StatusBadRequest,
		})

	case errors.Is(err, domain.ErrNoActiveAssignment):
		c.JSON(http.StatusNotFound, ErrorResponse{
			Error:   "NO_ACTIVE_ASSIGNMENT",
			Message: "User has no active role assignment in this tenant",
			Status:  http.StatusNotFound,
		})

	default:
		c.JSON(http.StatusInternalServerError, ErrorResponse{
			Error:   "INTERNAL_ERROR",
			Message: "An internal error occurred",
			Status:  http.StatusInternalServerError,
		})
	}
}
