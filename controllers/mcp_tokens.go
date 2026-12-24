package controllers

import (
	"errors"
	"log"
	"math"
	"net/http"
	"os"
	"strconv"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
	"gorm.io/gorm/clause"
	"mobile-backend-go/database"
	"mobile-backend-go/models"
)

const (
	maxMCPTokens    = 10
	maxMCPTokenName = 100
	maxMCPTokenDays = 366
)

var errTooManyMCPTokens = errors.New("too many MCP tokens")

// MCPEnabled reports whether the server offers MCP and lets users create tokens.
func MCPEnabled() bool { return os.Getenv("MCP_ENABLED") == "true" }

type mcpTokenView struct {
	models.MCPToken
	WorkspaceName string `json:"workspace_name"`
	// False when the user no longer belongs to the workspace, so the token does not work.
	HasAccess bool `json:"has_access"`
}

type mcpTokenList struct {
	Enabled bool           `json:"enabled"`
	Tokens  []mcpTokenView `json:"tokens"`
}

type createMCPTokenRequest struct {
	Name        string `json:"name"`
	WorkspaceID uint   `json:"workspace_id"`
	// Required. Zero means that the token does not expire.
	ExpiresInDays *int `json:"expires_in_days"`
}

type createdMCPToken struct {
	mcpTokenView
	Token string `json:"token"`
}

// ListMCPTokens godoc
// @Summary List own MCP tokens
// @Description enabled is false when MCP is off on this server. Token values are never returned.
// @Tags Profile
// @Security BearerAuth
// @Produce json
// @Success 200 {object} mcpTokenList
// @Router /api/profile/mcp-tokens [get]
func ListMCPTokens(c *gin.Context) {
	userID := c.MustGet("userID").(uint)
	out := mcpTokenList{Enabled: MCPEnabled(), Tokens: []mcpTokenView{}}
	if !out.Enabled {
		c.JSON(http.StatusOK, out)
		return
	}
	var tokens []models.MCPToken
	if err := database.DB.Where("user_id = ?", userID).Order("id DESC").Find(&tokens).Error; err != nil {
		mcpTokenFailure(c, "list", err)
		return
	}
	for _, token := range tokens {
		member, found, err := database.FindWorkspaceMember(database.DB, userID, token.WorkspaceID)
		if err != nil {
			mcpTokenFailure(c, "list", err)
			return
		}
		out.Tokens = append(out.Tokens, mcpTokenView{MCPToken: token, WorkspaceName: member.Workspace.Name, HasAccess: found})
	}
	c.JSON(http.StatusOK, out)
}

// CreateMCPToken godoc
// @Summary Create an MCP token
// @Description The token value is returned only in this response.
// @Tags Profile
// @Security BearerAuth
// @Accept json
// @Produce json
// @Param body body createMCPTokenRequest true "Token name, workspace and lifetime"
// @Success 201 {object} createdMCPToken
// @Failure 400 {object} map[string]string "Bad request"
// @Failure 403 {object} map[string]string "MCP is not available or no access to the workspace"
// @Failure 409 {object} map[string]string "Too many tokens"
// @Router /api/profile/mcp-tokens [post]
func CreateMCPToken(c *gin.Context) {
	userID := c.MustGet("userID").(uint)
	if !MCPEnabled() {
		c.JSON(http.StatusForbidden, gin.H{"error": "MCP is not available", "code": "mcp_unavailable"})
		return
	}
	var input createMCPTokenRequest
	if err := c.ShouldBindJSON(&input); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Invalid request payload"})
		return
	}
	input.Name = strings.TrimSpace(input.Name)
	if input.Name == "" || strings.ContainsFunc(input.Name, unicode.IsControl) || utf8.RuneCountInString(input.Name) > maxMCPTokenName {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Token name must have 1 to 100 printable characters", "field": "name"})
		return
	}
	if input.ExpiresInDays == nil || *input.ExpiresInDays < 0 || *input.ExpiresInDays > maxMCPTokenDays {
		c.JSON(http.StatusBadRequest, gin.H{"error": "Token lifetime must be 0 to 366 days", "field": "expires_in_days"})
		return
	}
	if input.WorkspaceID > math.MaxInt64 {
		input.WorkspaceID = 0 // no such workspace
	}
	member, found, err := database.FindWorkspaceMember(database.DB, userID, input.WorkspaceID)
	if err != nil {
		mcpTokenFailure(c, "create", err)
		return
	}
	if !found {
		c.JSON(http.StatusForbidden, gin.H{"error": "Workspace access denied", "field": "workspace_id"})
		return
	}
	secret := models.NewMCPTokenSecret()
	hash, _ := models.HashMCPToken(secret)
	token := models.MCPToken{UserID: userID, WorkspaceID: input.WorkspaceID, Name: input.Name, TokenHash: hash}
	if *input.ExpiresInDays > 0 {
		expires := time.Now().UTC().AddDate(0, 0, *input.ExpiresInDays)
		token.ExpiresAt = &expires
	}
	err = database.DB.Transaction(func(tx *gorm.DB) error {
		// The lock keeps parallel requests from exceeding the limit.
		if err := tx.Clauses(clause.Locking{Strength: "UPDATE"}).Select("id").First(&models.User{}, userID).Error; err != nil {
			return err
		}
		var count int64
		if err := tx.Model(&models.MCPToken{}).Where("user_id = ?", userID).Count(&count).Error; err != nil {
			return err
		}
		if count >= maxMCPTokens {
			return errTooManyMCPTokens
		}
		return tx.Create(&token).Error
	})
	if errors.Is(err, errTooManyMCPTokens) {
		c.JSON(http.StatusConflict, gin.H{"error": "Revoke an unused token first", "code": "too_many_tokens"})
		return
	}
	if err != nil {
		mcpTokenFailure(c, "create", err)
		return
	}
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusCreated, createdMCPToken{mcpTokenView: mcpTokenView{MCPToken: token, WorkspaceName: member.Workspace.Name, HasAccess: true}, Token: secret})
}

// RevokeMCPToken godoc
// @Summary Revoke an own MCP token
// @Tags Profile
// @Security BearerAuth
// @Produce json
// @Param id path int true "Token ID"
// @Success 200 {object} map[string]string
// @Failure 404 {object} map[string]string "Token not found"
// @Router /api/profile/mcp-tokens/{id} [delete]
func RevokeMCPToken(c *gin.Context) {
	id, err := strconv.ParseUint(c.Param("id"), 10, 32)
	if err != nil {
		c.JSON(http.StatusNotFound, gin.H{"error": "Token not found"})
		return
	}
	// Allowed even when MCP is off, so a token can always be withdrawn.
	result := database.DB.Where("id = ? AND user_id = ?", id, c.MustGet("userID").(uint)).Delete(&models.MCPToken{})
	if result.Error != nil {
		mcpTokenFailure(c, "revoke", result.Error)
		return
	}
	if result.RowsAffected == 0 {
		c.JSON(http.StatusNotFound, gin.H{"error": "Token not found"})
		return
	}
	c.JSON(http.StatusOK, gin.H{"message": "Token revoked"})
}

func mcpTokenFailure(c *gin.Context, action string, err error) {
	log.Printf("Failed to %s MCP token: %v", action, err)
	c.JSON(http.StatusInternalServerError, gin.H{"error": "Failed to " + action + " token"})
}
