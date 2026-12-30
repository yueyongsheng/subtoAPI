package handler

import (
	"github.com/Wei-Shaw/sub2api/internal/conversation"
	"github.com/Wei-Shaw/sub2api/internal/server/middleware"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/require"
	"net/http"
	"net/http/httptest"
	"strings"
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

func TestHistoryAdministrationRequiresAdminJWT(t *testing.T) {
	h := &HistoryHandler{history: conversation.New(nil)}
	for _, tc := range []struct{ role, method string }{
		{"user", "jwt"}, {"admin", "admin_api_key"}, {"admin", "mcp_oauth"}, {"admin", ""}, {"", "jwt"},
	} {
		for _, action := range []gin.HandlerFunc{h.AdminRecordPreview, h.AdminRecordApply, h.AdminRecordEvents, h.AdminBulkPreview, h.AdminBulkDelete, h.AdminDelete, h.AdminThreads, h.AdminSave, h.AdminSettings} {
			rec := httptest.NewRecorder()
			c, _ := gin.CreateTestContext(rec)
			c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 1})
			c.Set(string(middleware.ContextKeyUserRole), tc.role)
			c.Set("auth_method", tc.method)
			c.Request = httptest.NewRequest(http.MethodDelete, "/api/v1/admin/history/1/keys/11/threads/example", nil)
			action(c)
			require.Equal(t, http.StatusForbidden, rec.Code)
			require.Contains(t, rec.Header().Get("Cache-Control"), "no-store")
		}
	}
}

func TestHistoryDeletionRequiresExplicitAdminConfirmation(t *testing.T) {
	h := &HistoryHandler{history: conversation.New(nil)}
	for _, tc := range []struct {
		method, body string
		fn           gin.HandlerFunc
	}{
		{http.MethodPost, `{"scope":"keys","key_ids":[11],"token":"review"}`, h.AdminBulkDelete},
		{http.MethodPost, `{"scope":"platform","action":"start","confirm":true}`, h.AdminRecordApply},
		{http.MethodPost, `{"scope":"keys","key_ids":[],"user_id":1,"action":"close"}`, h.AdminRecordPreview},
		{http.MethodPost, `{"scope":"platform","action":"start","user_id":1}`, h.AdminRecordPreview},
		{http.MethodPost, `{"scope":"single","key_ids":[11],"user_id":1,"generation":1,"action":"start"}`, h.AdminRecordApply},
		{http.MethodPost, `{"scope":"account","user_id":1,"action":"start","allowed":true}`, h.AdminRecordPreview},
		{http.MethodPost, `{"keys":[{"id":11,"generation":2}]}`, h.PauseOwned},
		{http.MethodPut, `{"user_id":1,"keys":[{"id":11,"authorized_resume":true}]}`, h.AdminSave},
		{http.MethodPost, `{"scope":"keys","key_ids":[11],"confirm":true}`, h.AdminBulkDelete},
		{http.MethodPost, `{"scope":"account","confirm":true,"token":"review"}`, h.AdminBulkDelete},
		{http.MethodPost, `{"scope":"account","confirm":true,"token":"review","confirm_user_id":2}`, h.AdminBulkDelete},
		{http.MethodPost, `{"scope":"account","key_id":11}`, h.AdminBulkPreview},
		{http.MethodPost, `{"scope":"account"}{}`, h.AdminBulkPreview},
		{http.MethodPost, `{"scope":"keys","key_ids":[11],"confirm":true}`, h.AdminBulkPreview},
		{http.MethodDelete, `{"last_id":1,"turns":1}`, h.AdminDelete},
		{http.MethodDelete, `{"last_id":1,"turns":1,"confirm":false}`, h.AdminDelete},
		{http.MethodPut, `{"title":null}`, h.Rename},
		{http.MethodPut, `{}`, h.Rename},
		{http.MethodDelete, `{"title":"attempt"}`, h.Rename},
	} {
		rec := httptest.NewRecorder()
		c, _ := gin.CreateTestContext(rec)
		c.Set(string(middleware.ContextKeyUser), middleware.AuthSubject{UserID: 9})
		c.Set(string(middleware.ContextKeyUserRole), "admin")
		c.Set("auth_method", "jwt")
		c.Params = gin.Params{{Key: "id", Value: "1"}, {Key: "key", Value: "11"}, {Key: "thread", Value: strings.Repeat("a", 64)}}
		c.Request = httptest.NewRequest(tc.method, "/", strings.NewReader(tc.body))
		tc.fn(c)
		require.Equal(t, http.StatusBadRequest, rec.Code)
	}
}
