package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/conversation"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestHistoryRequiresWebLogin(t *testing.T) {
	h := &HistoryHandler{history: conversation.New(nil)}
	for _, method := range []string{"", "admin_api_key", "mcp_oauth"} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/admin/history/1", nil)
		if method != "" {
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
			c.Set("auth_method", method)
		}
		h.AdminSettings(c)
		require.Equal(t, 403, rec.Code)
		require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
	}
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	c.Request = httptest.NewRequest(http.MethodGet, "/api/v1/history/settings", nil)
	c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
	h.Settings(c)
	require.Equal(t, 403, rec.Code)
}
func TestHistoryWriterPreservesStream(t *testing.T) {
	rec := httptest.NewRecorder()
	c, _ := gin.CreateTestContext(rec)
	w := &historyWriter{ResponseWriter: c.Writer, tap: &conversation.Tap{}}
	require.Same(t, c.Writer, w.Unwrap())
	w.Header().Set("Content-Type", "text/event-stream")
	prefix := "event: response.output_text.delta\n"
	n, err := w.WriteString(prefix)
	require.NoError(t, err)
	require.Equal(t, len(prefix), n)
	w.Flush()
	require.True(t, rec.Flushed)
	require.Equal(t, prefix, rec.Body.String())
	data := []byte("data: {}\n\n")
	_, err = w.Write(data)
	require.NoError(t, err)
	require.Equal(t, prefix+string(data), rec.Body.String())
	require.Equal(t, "text/event-stream", rec.Header().Get("Content-Type"))
}
