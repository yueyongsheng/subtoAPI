//go:build history_r2

package conversation

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"regexp"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/aws/aws-sdk-go-v2/service/s3/types"
	"github.com/google/uuid"
)

// Run explicitly on a new private R2 bucket, with the application disabled.
// Never print credentials, object names, endpoints or response bodies.
func TestHistoryR2Probe(t *testing.T) {
	expected := strings.TrimSpace(os.Getenv("HISTORY_R2_PROBE_BUCKET"))
	if expected == "" {
		t.Skip("no dedicated bucket selected")
	}
	b, key, err := configuredStorage()
	base := strings.TrimSuffix(historyEnv("S3_ENDPOINT"), "/")
	if err != nil || historyEnv("ENABLED") != "false" || b.name != expected ||
		!regexp.MustCompile(`^[a-z0-9][a-z0-9-]{1,61}[a-z0-9]$`).MatchString(expected) ||
		!regexp.MustCompile(`^https://[0-9a-f]{32}(?:\.(?:eu|fedramp))?\.r2\.cloudflarestorage\.com$`).MatchString(base) {
		t.Fatal("check the dedicated bucket, R2 endpoint, key configuration and disabled application switch")
	}
	checkR2RoundTrip(t, b, key, base, &http.Client{})
}

func checkR2RoundTrip(t *testing.T, b remoteBucket, key []byte, base string, client *http.Client) {
	t.Helper()
	ctx, done := context.WithTimeout(t.Context(), 25*time.Second)
	defer done()
	s := &Service{}
	s.setKey(key)
	name := "history/v1/7d/probe/" + uuid.NewString()
	plain := []byte("synthetic history storage check " + uuid.NewString())
	encrypted := s.seal(name, plain)
	// This isolated object is never linked to application metadata. Always try
	// to remove it, even if the PUT times out after the provider received it.
	defer func() {
		cleanup, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()
		if b.remove(cleanup, name) != nil {
			t.Error("probe object cleanup failed; inspect the dedicated probe prefix")
			return
		}
		_, err := b.get(cleanup, name)
		var missing *types.NoSuchKey
		if !errors.As(err, &missing) {
			t.Error("post-delete GET did not confirm NoSuchKey")
		}
	}()
	if b.put(ctx, name, encrypted) != nil {
		t.Fatal("probe PUT failed")
	}
	data, err := b.get(ctx, name)
	if err != nil || !bytes.Equal(data, encrypted) || bytes.Contains(data, plain) {
		t.Fatal("ciphertext round-trip failed")
	}
	v, err := s.open(name, data)
	if err != nil || !bytes.Equal(v, plain) {
		t.Fatal("probe decryption failed")
	}
	wrong := &Service{}
	other := make([]byte, 32)
	if _, err = rand.Read(other); err != nil {
		t.Fatal("probe fixture generation failed")
	}
	wrong.setKey(other)
	if _, err = wrong.open(name, data); err == nil {
		t.Fatal("wrong key accepted")
	}
	request, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/"+b.name+"/"+name, nil)
	if err != nil {
		t.Fatal("probe endpoint invalid")
	}
	public := *client
	public.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
	resp, err := public.Do(request)
	if err != nil {
		t.Fatal("anonymous access check inconclusive")
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusForbidden && resp.StatusCode != http.StatusUnauthorized {
		t.Fatal("anonymous access did not return an explicit denial")
	}
}

func TestHistoryR2ProbeLocal(t *testing.T) {
	var mu sync.Mutex
	var object []byte
	var steps []string
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !strings.HasPrefix(r.URL.Path, "/fixture/history/v1/7d/probe/") {
			w.WriteHeader(400)
			return
		}
		if r.Header.Get("Authorization") == "" {
			steps = append(steps, "anonymous")
			w.WriteHeader(403)
			return
		}
		steps = append(steps, r.Method)
		switch r.Method {
		case http.MethodPut:
			object, _ = io.ReadAll(r.Body)
		case http.MethodGet:
			if object == nil {
				w.Header().Set("Content-Type", "application/xml")
				w.WriteHeader(404)
				_, _ = io.WriteString(w, "<Error><Code>NoSuchKey</Code></Error>")
				return
			}
			_, _ = w.Write(object)
		case http.MethodDelete:
			object = nil
			w.WriteHeader(204)
		default:
			w.WriteHeader(405)
		}
	}))
	defer srv.Close()
	b := remoteBucket{client: s3.New(s3.Options{Region: "auto", BaseEndpoint: aws.String(srv.URL), UsePathStyle: true, Credentials: credentials.NewStaticCredentialsProvider("fixture", "fixture", ""), HTTPClient: srv.Client(), RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, RetryMaxAttempts: 1}), name: "fixture"}
	checkR2RoundTrip(t, b, make([]byte, 32), srv.URL, srv.Client())
	mu.Lock()
	defer mu.Unlock()
	if object != nil || strings.Join(steps, ",") != "PUT,GET,anonymous,DELETE,GET" {
		t.Fatal("unexpected probe requests or remaining fixture")
	}
}
