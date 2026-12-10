package handler

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"net/http"
	"strconv"

	"github.com/Yukinoshita03/llm-token-gateway/internal/model"
	"github.com/Yukinoshita03/llm-token-gateway/internal/store"
	"github.com/gin-gonic/gin"
	"gorm.io/gorm"
)

type createKeyRequest struct {
	BalanceMicro int64 `json:"balance_micro"`
	RpmLimit     int   `json:"rpm_limit"`
	TpmLimit     int   `json:"tpm_limit"`
}

type topUpRequest struct {
	DeltaMicro int64 `json:"delta_micro"`
}

type updateStatusRequest struct {
	Status *int8 `json:"status"`
}

type AdminHandler struct {
	repo *store.ApiKeyRepository
}

func NewAdminHandler(repo *store.ApiKeyRepository) *AdminHandler {
	return &AdminHandler{repo: repo}
}

func parseIDParam(c *gin.Context) (int64, bool) {
	id, err := strconv.ParseInt(c.Param("id"), 10, 64)
	if err != nil || id <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "invalid key id"})
		return 0, false
	}
	return id, true
}

func (h *AdminHandler) CreateKey(c *gin.Context) {
	var req createKeyRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.BalanceMicro < 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "balance_micro must be >= 0"})
		return
	}
	if req.RpmLimit <= 0 {
		req.RpmLimit = 60
	}
	if req.TpmLimit <= 0 {
		req.TpmLimit = 60000
	}

	var b [24]byte
	if _, err := rand.Read(b[:]); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": "failed to generate key"})
		return
	}
	rawKey := "sk-" + hex.EncodeToString(b[:])

	key := &model.ApiKeys{
		KeyHash:      store.HashRawKey(rawKey),
		BalanceMicro: req.BalanceMicro,
		RpmLimit:     req.RpmLimit,
		TpmLimit:     req.TpmLimit,
		Status:       1,
	}
	if err := h.repo.CreateKey(c.Request.Context(), key); err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusCreated, gin.H{
		"api_key": rawKey,
		"key":     key,
	})
}

func (h *AdminHandler) TopUp(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}

	var req topUpRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.DeltaMicro <= 0 {
		c.JSON(http.StatusBadRequest, gin.H{"error": "delta_micro must be > 0"})
		return
	}

	if err := h.repo.TopUp(c.Request.Context(), id, req.DeltaMicro); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "api key not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "status": "ok"})
}

func (h *AdminHandler) UpdateStatus(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}

	var req updateStatusRequest
	if err := c.ShouldBindJSON(&req); err != nil {
		c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
		return
	}
	if req.Status == nil || (*req.Status != 0 && *req.Status != 1) {
		c.JSON(http.StatusBadRequest, gin.H{"error": "status must be 0 or 1"})
		return
	}

	if err := h.repo.UpdateStatus(c.Request.Context(), id, *req.Status); err != nil {
		if errors.Is(err, gorm.ErrRecordNotFound) {
			c.JSON(http.StatusNotFound, gin.H{"error": "api key not found"})
			return
		}
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{"id": id, "status": *req.Status})
}

func (h *AdminHandler) ListLedger(c *gin.Context) {
	id, ok := parseIDParam(c)
	if !ok {
		return
	}

	var afterID int64
	if raw := c.Query("after_id"); raw != "" {
		v, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || v < 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid after_id"})
			return
		}
		afterID = v
	}

	var limit int
	if raw := c.Query("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			c.JSON(http.StatusBadRequest, gin.H{"error": "invalid limit"})
			return
		}
		limit = v
	}

	items, nextAfterID, hasMore, err := h.repo.ListLedgerByKey(c.Request.Context(), id, afterID, limit)
	if err != nil {
		c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
		return
	}
	c.JSON(http.StatusOK, gin.H{
		"items":         items,
		"next_after_id": nextAfterID,
		"has_more":      hasMore,
	})
}
