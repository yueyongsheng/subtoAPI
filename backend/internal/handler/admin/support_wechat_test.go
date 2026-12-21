package admin

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/service"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
)

func TestSupportQRRequestBounds(t *testing.T) {
	h := &SettingHandler{}
	r := gin.New()
	r.PUT("/qr", h.PublishSupportQR)
	r.POST("/qr/restore", h.RestoreSupportQR)
	for _, tt := range []struct {
		method, path string
		size         int
	}{
		{http.MethodPut, "/qr", 0}, {http.MethodPut, "/qr?revision=-1", 0},
		{http.MethodPut, "/qr?revision=0", service.MaxSupportQRBytes + 1},
		{http.MethodPost, "/qr/restore", 0},
	} {
		w := httptest.NewRecorder()
		r.ServeHTTP(w, httptest.NewRequest(tt.method, tt.path, bytes.NewReader(make([]byte, tt.size))))
		require.Equal(t, 400, w.Code)
		require.Contains(t, w.Header().Get("Cache-Control"), "no-store")
	}
}
