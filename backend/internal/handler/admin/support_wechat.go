package admin

import (
	"io"
	"net/http"
	"strconv"

	"github.com/Wei-Shaw/sub2api/internal/pkg/response"
	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
)

func (h *SettingHandler) GetSupportQR(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	view, err := h.settingService.GetSupportQRAdmin(c.Request.Context())
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

func (h *SettingHandler) PublishSupportQR(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	revision, err := strconv.ParseUint(c.Query("revision"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Missing or invalid revision")
		return
	}
	data, err := io.ReadAll(http.MaxBytesReader(c.Writer, c.Request.Body, service.MaxSupportQRBytes))
	if err != nil {
		response.BadRequest(c, "Expected an image of at most 2 MB")
		return
	}
	view, err := h.settingService.PublishSupportQR(c.Request.Context(), revision, data, c.Query("expires_on"))
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}

func (h *SettingHandler) RestoreSupportQR(c *gin.Context) {
	c.Header("Cache-Control", "private, no-store")
	revision, err := strconv.ParseUint(c.Query("revision"), 10, 64)
	if err != nil {
		response.BadRequest(c, "Missing or invalid revision")
		return
	}
	view, err := h.settingService.RestoreSupportQR(c.Request.Context(), revision)
	if err != nil {
		response.ErrorFrom(c, err)
		return
	}
	response.Success(c, view)
}
