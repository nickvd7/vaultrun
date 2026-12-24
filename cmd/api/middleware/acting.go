package middleware

import (
	"net/http"
	"time"

	"github.com/gin-gonic/gin"

	"github.com/nickvd7/vaultrun/internal/audit"
)

// ActingUserClaim accepts X-VaultRun-Acting-User only when the claim verifies
// with ACTING_USER_SECRET. A missing header leaves the request unchanged.
// A name in the body is not read.
func ActingUserClaim(secret string) gin.HandlerFunc {
	return func(c *gin.Context) {
		claim := c.GetHeader(audit.ActingUserHeader)
		if claim == "" {
			c.Next()
			return
		}
		user, err := audit.VerifyActingUser(secret, claim, time.Now())
		if err != nil {
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{"error": "acting user claim is not valid"})
			return
		}
		c.Request = c.Request.WithContext(audit.WithActingUser(c.Request.Context(), user))
		c.Next()
	}
}
