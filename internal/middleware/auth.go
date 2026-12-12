package middleware

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/store"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

const APIKeyContextKey = "api_key"

// KeyLookup 只声明鉴权需要的查询方法。
type KeyLookup interface {
	GetKeyByHash(ctx context.Context, hash string) (*model.ApiKeys, error)
}

// parseBearer 只提取原始 API Key。密钥是否存在、是否启用由后续查库判断。
func parseBearer(header string) (rawKey string, ok bool) {
	parts := strings.Fields(header)

	if len(parts) != 2 || !strings.EqualFold(parts[0], "Bearer") {
		return "", false
	}
	rawKey = parts[1]
	if len(rawKey) <= 3 || !strings.HasPrefix(rawKey, "sk-") {
		return "", false
	}
	return rawKey, true
}

// APIKeyAuth 只允许已启用的 API Key 访问后续处理器。
func APIKeyAuth(repo KeyLookup) gin.HandlerFunc {
	return func(c *gin.Context) {
		// 1. 获取并解析 Authorization
		bearer := c.GetHeader("Authorization")
		sk, ok := parseBearer(bearer)
		if !ok {
			c.Header("WWW-Authenticate", "Bearer")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "missing or invalid API key",
			})
			return
		}

		// 2. 计算 SHA256 哈希
		hash := store.HashRawKey(sk)

		// 3. 查询 MySQL
		key, err := repo.GetKeyByHash(c.Request.Context(), hash)

		// 4. 密钥不存在
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.Header("WWW-Authenticate", "Bearer")
			c.AbortWithStatusJSON(http.StatusUnauthorized, gin.H{
				"error": "invalid API key",
			})
			return
		}

		// 5. 数据库异常
		if err != nil || key == nil {
			c.AbortWithStatusJSON(http.StatusInternalServerError, gin.H{
				"error": "API key lookup failed",
			})
			return
		}

		// 6. 密钥被禁用
		if key.Status != 1 {
			c.AbortWithStatusJSON(http.StatusForbidden, gin.H{
				"error": "API key disabled",
			})
			return
		}

		// 7. 注入身份并放行
		c.Set(APIKeyContextKey, key)
		c.Next()
	}
}

// GetAPIKey 读取当前请求通过鉴权的密钥记录。
func GetAPIKey(c *gin.Context) (*model.ApiKeys, bool) {
	value, _ := c.Get(APIKeyContextKey)
	key, ok := value.(*model.ApiKeys)
	return key, ok && key != nil
}
