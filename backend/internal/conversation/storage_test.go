package conversation

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/stretchr/testify/require"
)

func TestHistoryStorageDisabledUnlessConfigured(t *testing.T) {
	for _, setting := range []string{"false", "true"} {
		t.Setenv("CONVERSATION_ENABLED", setting)
		t.Setenv("CONVERSATION_KEY_BASE64", "")
		t.Setenv("CONVERSATION_S3_ENDPOINT", "")
		s := New(&config.Config{})
		require.NotNil(t, s.db)
		require.Zero(t, s.db.Stats().OpenConnections)
		require.Nil(t, s.bucket)
		require.Equal(t, setting == "true", s.configError)
		require.False(t, s.Member(1))
		s.Close()
	}
}

func TestPrivateObjectRoundTrip(t *testing.T) {
	var mu sync.Mutex
	var body []byte
	var methods []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		methods = append(methods, r.Method)
		if r.URL.Path != "/private-fixture/history/v1/test" {
			w.WriteHeader(404)
			return
		}
		switch r.Method {
		case "PUT":
			body, _ = io.ReadAll(r.Body)
		case "GET":
			_, _ = w.Write(body)
		case "DELETE":
			body = nil
			w.WriteHeader(204)
		}
	}))
	defer srv.Close()
	s, _ := sandbox(t)
	b := remoteBucket{client: s3.New(s3.Options{Region: "auto", BaseEndpoint: aws.String(srv.URL), UsePathStyle: true, Credentials: aws.AnonymousCredentials{}, RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired}), name: "private-fixture"}
	s.bucket = b
	ctx := context.Background()
	name := "history/v1/test"
	plain := []byte("test conversation")
	ciphertext := s.seal(name, plain)
	require.NoError(t, b.put(ctx, name, ciphertext))
	v, err := s.fetch(ctx, name)
	require.NoError(t, err)
	require.Equal(t, plain, v)
	require.NoError(t, b.remove(ctx, name))
	mu.Lock()
	defer mu.Unlock()
	require.Empty(t, body)
	require.Equal(t, []string{"PUT", "GET", "DELETE"}, methods)
}
