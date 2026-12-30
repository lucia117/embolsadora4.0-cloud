package users

import (
	"net/http"
	"strconv"

	"github.com/gin-gonic/gin"
	"go.uber.org/zap"

	"github.com/tu-org/embolsadora-api/internal/api/handler/users/dto"
	"github.com/tu-org/embolsadora-api/internal/app/users"
	"github.com/tu-org/embolsadora-api/internal/domain"
	domainUsers "github.com/tu-org/embolsadora-api/internal/domain/users"
	"github.com/tu-org/embolsadora-api/internal/platform"
	"github.com/tu-org/embolsadora-api/internal/security"
)

// Handler handles user HTTP requests
type Handler struct {
	service *users.Service
	logger  *zap.Logger
}

// NewHandler creates a new user handler
func NewHandler(service *users.Service, logger *zap.Logger) *Handler {
	return &Handler{
		service: service,
		logger:  logger,
	}
}

// ListUsers handles GET /api/v1/users - list paginated users
func (h *Handler) ListUsers(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())
	// Middleware ensures tenant_id is present, no need to check here

	// Parse pagination params
	limit := 20
	offset := 0

	if l := c.Query("limit"); l != "" {
		parsed, err := strconv.Atoi(l)
		if err != nil || parsed < 1 || parsed > 100 {
			c.JSON(http.StatusBadRequest, ErrorResponse{
				Error:   "VALIDATION_ERROR",
				Message: "limit must be an integer between 1 and 100",
				Status:  http.StatusBadRequest,
			})
			return
		}
		limit = parsed
	}

	if o := c.Query("offset"); o != "" {
		parsed, err := strconv.Atoi(o)
		if err != nil || parsed < 0 {
			c.JSON(http.StatusBadRequest, ErrorResponse{
				Error:   "VALIDATION_ERROR",
				Message: "offset must be a non-negative integer",
				Status:  http.StatusBadRequest,
			})
			return
		}
		offset = parsed
	}

	h.logger.Debug("list users request", zap.String("tenant_id", tenantID), zap.Int("limit", limit), zap.Int("offset", offset))

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	users, total, err := h.service.ListUsers(c.Request.Context(), tenantID, limit, offset, includeGlobal)
	if err != nil {
		h.logger.Error("list users failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	// Convert to response DTOs
	userResponses := make([]dto.UserResponse, len(users))
	for i, user := range users {
		userResponses[i] = userToResponse(user)
	}

	response := dto.ListUsersResponse{
		Data: userResponses,
		Pagination: dto.PaginationMeta{
			Total:  total,
			Count:  len(userResponses),
			Limit:  limit,
			Offset: offset,
		},
	}

	c.JSON(http.StatusOK, response)
}

// GetUser handles GET /api/v1/users/:id - get a specific user
func (h *Handler) GetUser(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	userID := c.Param("id")
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "MISSING_PARAM",
			Message: "User ID is required",
			Status:  http.StatusBadRequest,
		})
		return
	}

	h.logger.Debug("get user request", zap.String("tenant_id", tenantID), zap.String("user_id", userID))

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	crossTenant := security.IsCrossTenantRole(c.Request.Context())

	// If include=roles is requested, fetch user with role data
	if c.Query("include") == "roles" {
		uwr, err := h.service.GetUserWithRoles(c.Request.Context(), tenantID, userID, crossTenant, includeGlobal)
		if err != nil {
			h.logger.Error("get user with roles failed", zap.Error(err))
			HandleError(c, err)
			return
		}
		c.JSON(http.StatusOK, userWithRolesToResponse(uwr))
		return
	}

	user, err := h.service.GetUser(c.Request.Context(), tenantID, userID, crossTenant, includeGlobal)
	if err != nil {
		h.logger.Error("get user failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	c.JSON(http.StatusOK, userToResponse(user))
}

// ListPendingUsers handles GET /api/v1/users/pending - list users pending activation
func (h *Handler) ListPendingUsers(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	h.logger.Debug("list pending users request", zap.String("tenant_id", tenantID))

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	users, err := h.service.ListPendingUsers(c.Request.Context(), tenantID, includeGlobal)
	if err != nil {
		h.logger.Error("list pending users failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	data := make([]dto.UserResponse, 0, len(users))
	for _, u := range users {
		data = append(data, userToResponse(u))
	}

	c.JSON(http.StatusOK, gin.H{
		"data":  data,
		"total": len(data),
	})
}

// UpdateUserStatus handles PATCH /api/v1/users/:id/status - change user participation status
func (h *Handler) UpdateUserStatus(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	userID := c.Param("id")
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "MISSING_PARAM",
			Message: "User ID is required",
			Status:  http.StatusBadRequest,
		})
		return
	}

	// Extract caller ID from JWT context — fail explicitly if unavailable
	callerUUID := platform.UserID(c.Request.Context())
	if callerUUID == nil {
		c.JSON(http.StatusUnauthorized, ErrorResponse{
			Error:   "UNAUTHORIZED",
			Message: "Authenticated user identity not available",
			Status:  http.StatusUnauthorized,
		})
		return
	}
	callerID := callerUUID.String()

	var req dto.UpdateUserStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "INVALID_BODY",
			Message: "Request body is invalid: " + err.Error(),
			Status:  http.StatusBadRequest,
		})
		return
	}

	h.logger.Debug("update user status request",
		zap.String("tenant_id", tenantID),
		zap.String("user_id", userID),
		zap.String("status", req.Status))

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	crossTenant := security.IsCrossTenantRole(c.Request.Context())
	user, err := h.service.UpdateUserStatus(c.Request.Context(), tenantID, userID, callerID, req.Status, crossTenant, includeGlobal)
	if err != nil {
		h.logger.Error("update user status failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	c.JSON(http.StatusOK, userToResponse(user))
}

// CreateUser handles POST /api/v1/users - create a new user with active role assignment
func (h *Handler) CreateUser(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	callerUUID := platform.UserID(c.Request.Context())
	if callerUUID == nil {
		c.JSON(http.StatusUnauthorized, ErrorResponse{
			Error:   "UNAUTHORIZED",
			Message: "Authenticated user identity not available",
			Status:  http.StatusUnauthorized,
		})
		return
	}

	var req dto.CreateUserRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.logger.Warn("invalid create user request", zap.Error(err))
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "VALIDATION_ERROR",
			Message: err.Error(),
			Status:  http.StatusBadRequest,
		})
		return
	}

	h.logger.Debug("create user request", zap.String("tenant_id", tenantID), zap.String("email", req.Email), zap.String("role", req.Role))

	cmd := &domainUsers.CreateUserCommand{
		TenantID:   tenantID,
		FirstName:  req.FirstName,
		LastName:   req.LastName,
		Email:      req.Email,
		Role:       req.Role,
		Image:      req.Image,
		AssignedBy: callerUUID.String(),
	}

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	user, err := h.service.CreateUser(c.Request.Context(), tenantID, cmd, includeGlobal)
	if err != nil {
		h.logger.Error("create user failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	c.JSON(http.StatusCreated, userToResponse(user))
}

// UpdateMe handles PATCH /api/v1/users/me — self-service profile update
// (firstName/lastName propios). A diferencia de UpdateUser, no requiere RBAC:
// el userID sale del JWT vía platform.DomainUser(ctx), nunca del cliente, así
// que no hay forma de apuntar a otro usuario. dto.UpdateMeRequest tampoco tiene
// campo Role, así que tampoco hay forma de auto-asignarse un rol distinto.
func (h *Handler) UpdateMe(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	user, ok := platform.DomainUser(c.Request.Context()).(*domain.User)
	if !ok || user == nil {
		c.JSON(http.StatusUnauthorized, ErrorResponse{
			Error:   "UNAUTHORIZED",
			Message: "No se pudo resolver el usuario autenticado",
			Status:  http.StatusUnauthorized,
		})
		return
	}

	var req dto.UpdateMeRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		h.logger.Warn("invalid update me request", zap.Error(err))
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "VALIDATION_ERROR",
			Message: err.Error(),
			Status:  http.StatusBadRequest,
		})
		return
	}

	cmd := &domainUsers.UpdateUserCommand{
		TenantID:  tenantID,
		UserID:    user.ID,
		FirstName: req.FirstName,
		LastName:  req.LastName,
	}

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	updated, err := h.service.UpdateUser(c.Request.Context(), tenantID, user.ID, false, includeGlobal, cmd)
	if err != nil {
		h.logger.Error("update me failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	c.JSON(http.StatusOK, userToResponse(updated))
}

// UpdateUser handles PATCH /api/v1/users/:id - update a user
func (h *Handler) UpdateUser(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	userID := c.Param("id")
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "MISSING_PARAM",
			Message: "User ID is required",
			Status:  http.StatusBadRequest,
		})
		return
	}

	var req dto.UpdateUserRequest

	if err := c.ShouldBindJSON(&req); err != nil {
		h.logger.Warn("invalid update user request", zap.Error(err))
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "VALIDATION_ERROR",
			Message: err.Error(),
			Status:  http.StatusBadRequest,
		})
		return
	}

	h.logger.Debug("update user request", zap.String("tenant_id", tenantID), zap.String("user_id", userID))

	cmd := &domainUsers.UpdateUserCommand{
		TenantID:  tenantID,
		UserID:    userID,
		FirstName: req.FirstName,
		LastName:  req.LastName,
		Role:      req.Role,
		Image:     req.Image,
	}

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	crossTenant := security.IsCrossTenantRole(c.Request.Context())
	user, err := h.service.UpdateUser(c.Request.Context(), tenantID, userID, crossTenant, includeGlobal, cmd)
	if err != nil {
		h.logger.Error("update user failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	c.JSON(http.StatusOK, userToResponse(user))
}

// DeleteUser handles DELETE /api/v1/users/:id - soft delete a user
func (h *Handler) DeleteUser(c *gin.Context) {
	tenantID := platform.TenantID(c.Request.Context())

	userID := c.Param("id")
	if userID == "" {
		c.JSON(http.StatusBadRequest, ErrorResponse{
			Error:   "MISSING_PARAM",
			Message: "User ID is required",
			Status:  http.StatusBadRequest,
		})
		return
	}

	callerUUID := platform.UserID(c.Request.Context())
	if callerUUID == nil {
		c.JSON(http.StatusUnauthorized, ErrorResponse{
			Error:   "UNAUTHORIZED",
			Message: "Authenticated user identity not available",
			Status:  http.StatusUnauthorized,
		})
		return
	}

	h.logger.Debug("delete user request", zap.String("tenant_id", tenantID), zap.String("user_id", userID))

	includeGlobal := security.CanSeePlatformInternals(c.Request.Context())
	crossTenant := security.IsCrossTenantRole(c.Request.Context())
	err := h.service.DeleteUser(c.Request.Context(), tenantID, userID, callerUUID.String(), crossTenant, includeGlobal)
	if err != nil {
		h.logger.Error("delete user failed", zap.Error(err))
		HandleError(c, err)
		return
	}

	c.Status(http.StatusNoContent)
}

// userWithRolesToResponse converts a UserWithRoles domain object to a response DTO.
func userWithRolesToResponse(uwr *domainUsers.UserWithRoles) dto.UserWithRolesResponse {
	roles := make([]dto.RoleInfo, 0, len(uwr.Roles))
	for _, r := range uwr.Roles {
		perms := r.Permissions
		if perms == nil {
			perms = []string{}
		}
		roles = append(roles, dto.RoleInfo{
			ID:          r.ID,
			Name:        r.Name,
			Permissions: perms,
		})
	}
	return dto.UserWithRolesResponse{
		UserResponse: userToResponse(&uwr.User),
		Roles:        roles,
	}
}

// userToResponse converts a domain user to a response DTO
func userToResponse(user *domainUsers.User) dto.UserResponse {
	return dto.UserResponse{
		ID:        user.ID,
		FirstName: user.FirstName,
		LastName:  user.LastName,
		Email:     user.Email,
		Role:      user.Role,
		TenantID:  user.TenantID,
		Status:    user.Status,
		Image:     user.Image,
		CreatedAt: user.CreatedAt,
		UpdatedAt: user.UpdatedAt,
		DeletedAt: user.DeletedAt,
	}
}
