// Package conversation implements optional, off-path text history for Codex HTTP streams.
package conversation

import (
	"bytes"
	"context"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/sha256"
	"database/sql"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/Wei-Shaw/sub2api/internal/config"
	"github.com/aws/aws-sdk-go-v2/aws"
	"github.com/aws/aws-sdk-go-v2/credentials"
	"github.com/aws/aws-sdk-go-v2/service/s3"
	"github.com/google/uuid"
	"github.com/lib/pq"
	"github.com/shirou/gopsutil/v4/disk"
)

// Objects are private and accessed only by the server. No presigned URLs or local spill.
type bucket interface {
	put(context.Context, string, []byte) error
	get(context.Context, string) ([]byte, error)
	remove(context.Context, string) error
}
type remoteBucket struct {
	client *s3.Client
	name   string
}

func (b remoteBucket) put(ctx context.Context, n string, v []byte) error {
	_, err := b.client.PutObject(ctx, &s3.PutObjectInput{Bucket: &b.name, Key: &n, Body: bytes.NewReader(v), ContentType: aws.String("application/octet-stream")})
	return err
}
func (b remoteBucket) get(ctx context.Context, n string) ([]byte, error) {
	o, err := b.client.GetObject(ctx, &s3.GetObjectInput{Bucket: &b.name, Key: &n})
	if err != nil {
		return nil, err
	}
	defer func() { _ = o.Body.Close() }()
	return io.ReadAll(io.LimitReader(o.Body, maxObject+1))
}
func (b remoteBucket) remove(ctx context.Context, n string) error {
	_, err := b.client.DeleteObject(ctx, &s3.DeleteObjectInput{Bucket: &b.name, Key: &n})
	return err
}

func historyEnv(k string) string { return strings.TrimSpace(os.Getenv("CONVERSATION_" + k)) }

// The operator probe and the worker use the same SDK and endpoint configuration.
// Loading it must not start ingestion or open a database connection.
func configuredStorage() (remoteBucket, []byte, error) {
	u, err := url.Parse(historyEnv("S3_ENDPOINT"))
	key, e := base64.StdEncoding.DecodeString(historyEnv("KEY_BASE64"))
	name, access, secret := historyEnv("S3_BUCKET"), historyEnv("S3_ACCESS_KEY"), historyEnv("S3_SECRET_KEY")
	if err != nil || u.Scheme != "https" || u.Hostname() == "" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || e != nil || len(key) != 32 || name == "" || access == "" || secret == "" {
		return remoteBucket{}, nil, errUnavailable
	}
	// Catch accidental reuse when backup settings are already present. Never
	// import backup credentials into the application just to run this check.
	if name == strings.TrimSpace(os.Getenv("R2_BUCKET")) || access == strings.TrimSpace(os.Getenv("R2_ACCESS_KEY_ID")) || secret == strings.TrimSpace(os.Getenv("R2_SECRET_ACCESS_KEY")) {
		return remoteBucket{}, nil, errUnavailable
	}
	region := historyEnv("S3_REGION")
	if region == "" {
		region = "auto"
	}
	client := s3.New(s3.Options{
		Region: region, Credentials: credentials.NewStaticCredentialsProvider(access, secret, ""),
		BaseEndpoint: aws.String(u.String()), UsePathStyle: true,
		RequestChecksumCalculation: aws.RequestChecksumCalculationWhenRequired, RetryMaxAttempts: 2,
	})
	return remoteBucket{client, name}, key, nil
}

const historyConnections = 4

// Use the same business database, but never take a connection from the
// gateway pool. Settings apply only to these connections, including when
// an administrator inspects configuration while recording is off.
func historyDB(cfg *config.Config) (*sql.DB, error) {
	if cfg == nil {
		return nil, errUnavailable
	}
	connector, err := pq.NewConnector(cfg.Database.DSNWithTimezone(cfg.Timezone) +
		" application_name=conversation_history connect_timeout=2 statement_timeout=2000 lock_timeout=250 max_parallel_workers_per_gather=0 work_mem=2MB jit=off")
	if err != nil {
		return nil, errUnavailable
	}
	db := sql.OpenDB(connector) // Lazy: no connection until the first history operation.
	db.SetMaxOpenConns(historyConnections)
	db.SetMaxIdleConns(2)
	db.SetConnMaxIdleTime(2 * time.Minute)
	db.SetConnMaxLifetime(30 * time.Minute)
	return db, nil
}

// A separate encryption key and dedicated bucket are mandatory. Never use backup credentials.
func New(cfg *config.Config) *Service {
	s := &Service{}
	db, err := historyDB(cfg)
	if err != nil {
		s.configError = true
		return s
	}
	s.db = db
	s.closeDB = db.Close
	if historyEnv("ENABLED") != "true" {
		return s
	}
	b, key, err := configuredStorage()
	if err != nil {
		s.configError = true
		return s
	}
	root := historyEnv("DISK_PATH")
	s.guard = newDiskGuard(root)
	if root == "" {
		root = "/"
	}
	s.init(b, key, func() (float64, error) {
		u, e := disk.Usage(root)
		if e != nil {
			return 0, e
		}
		if u == nil || u.Total == 0 || u.Used > u.Total || u.Free > u.Total-u.Used || u.Used+u.Free == 0 {
			return 0, errUnavailable
		}
		// Exclude blocks reserved by the OS. Compare before display rounding.
		return 100 * float64(u.Used) / float64(u.Used+u.Free), nil
	})
	s.loadHandovers(root)
	s.start()
	return s
}

func (s *Service) setKey(key []byte) {
	block, err := aes.NewCipher(key)
	if err != nil {
		panic(err)
	}
	s.cipher, err = cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		panic(err)
	}
	mac := hmac.New(sha256.New, key)
	_, _ = mac.Write([]byte("conversation matching v1"))
	s.matchKey = mac.Sum(nil)
}
func (s *Service) digest(parts ...any) string {
	m := hmac.New(sha256.New, s.matchKey)
	for _, v := range parts {
		p := fmt.Sprint(v)
		fmt.Fprintf(m, "%d:", len(p))
		_, _ = m.Write([]byte(p))
	}
	return hex.EncodeToString(m.Sum(nil))
}
func (s *Service) seal(aad string, data []byte) []byte {
	// NewGCMWithRandomNonce generates and prepends the nonce. Its nonce argument must be empty.
	return s.cipher.Seal(nil, nil, data, []byte(aad)) // #nosec G407 -- nonce supplied internally by crypto/cipher.
}
func (s *Service) open(aad string, data []byte) ([]byte, error) {
	if len(data) > maxObject || len(data) < s.cipher.Overhead() {
		return nil, errUnavailable
	}
	return s.cipher.Open(nil, nil, data, []byte(aad))
}
func (s *Service) upload(ctx context.Context, grant grant, plain []byte) (string, time.Time, error) {
	name := fmt.Sprintf("history/v1/%dd/qa/%s/%s/%s", grant.days, s.digest("owner", grant.owner)[:20], s.digest("key", grant.key)[:20], uuid.NewString())
	data := s.seal(name, plain)
	if len(data) > maxObject {
		return "", time.Time{}, errUnavailable
	}
	// Create a cleanup lease before a PUT. In-flight uploads have a shorter deadline than the lease.
	// Anchor visibility before the object starts ageing. A slow PUT must not
	// cause a lifecycle rule to expire the body while its title is still live.
	var leasedAt time.Time
	if err := s.db.QueryRowContext(ctx, `INSERT INTO conversation_objects(object_name,purge_after) VALUES ($1,now()+interval '10 minutes') RETURNING now()`, name).Scan(&leasedAt); err != nil {
		return "", time.Time{}, err
	}
	if err := s.bucket.put(ctx, name, data); err != nil {
		return "", time.Time{}, err
	}
	return name, leasedAt, nil
}
func (s *Service) fetch(ctx context.Context, name string) ([]byte, error) {
	data, err := s.bucket.get(ctx, name)
	if err != nil {
		return nil, err
	}
	return s.open(name, data)
}

// Cleanup remains active while the disk guard or an account pauses ingestion.
func (s *Service) sweep(ctx context.Context) error {
	if err := s.sweepReports(ctx); err != nil {
		s.failed("reports")
	}
	if _, err := s.db.ExecContext(ctx, `DELETE FROM conversation_deleted_messages WHERE (api_key_id,match_id) IN (
 SELECT api_key_id,match_id FROM conversation_deleted_messages WHERE expires_at<=now() ORDER BY expires_at LIMIT 500 FOR UPDATE SKIP LOCKED)`); err != nil {
		return err
	}
	// Retiring a credential revokes access immediately. It is not a manual
	// archive deletion. Normal expiry and account erasure still apply.
	if _, err := s.db.ExecContext(ctx, `WITH removed_keys AS MATERIALIZED (
 SELECT k.api_key_id FROM conversation_keys k JOIN users u ON u.id=k.user_id
 WHERE u.deleted_at IS NOT NULL
 ), expired AS (
 SELECT id FROM conversation_turns WHERE expires_at<=now() ORDER BY expires_at LIMIT 500 FOR UPDATE SKIP LOCKED
 ), removed AS (
 SELECT t.id FROM removed_keys k CROSS JOIN LATERAL (
 SELECT id FROM conversation_turns WHERE api_key_id=k.api_key_id AND expires_at>now()
 LIMIT 500 FOR UPDATE SKIP LOCKED) t LIMIT 500
 ) DELETE FROM conversation_turns WHERE id IN (SELECT id FROM expired UNION ALL SELECT id FROM removed LIMIT 500)`); err != nil {
		return err
	}
	rows, err := s.db.QueryContext(ctx, `SELECT object_name FROM conversation_objects WHERE turn_id IS NULL AND purge_after<=now() ORDER BY purge_after LIMIT 500`)
	if err != nil {
		return err
	}
	var names []string
	for rows.Next() {
		var name string
		if err = rows.Scan(&name); err != nil {
			_ = rows.Close()
			return err
		}
		names = append(names, name)
	}
	if err = rows.Close(); err != nil {
		return err
	}
	if err = rows.Err(); err != nil {
		return err
	}
	// Keep object deletes sequential; commit the bookkeeping in small batches.
	// No SQL connection or transaction is held across remote calls. Retrying a
	// successful delete after an interrupted batch is safe for the private bucket.
	var failures int
	for len(names) > 0 {
		size := min(25, len(names))
		var removed, retry []string
		started := time.Now()
		for _, n := range names[:size] {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			op, cancel := context.WithTimeout(ctx, 4*time.Second)
			err = s.bucket.remove(op, n)
			cancel()
			if err != nil {
				failures++
				retry = append(retry, n)
			} else {
				removed = append(removed, n)
			}
			// Flush slow batches early so failed names can move behind healthy ones.
			if time.Since(started) >= time.Second {
				break
			}
		}
		if len(removed) > 0 {
			if _, err = s.db.ExecContext(ctx, `DELETE FROM conversation_objects WHERE turn_id IS NULL AND object_name=ANY($1::text[])`, pq.Array(removed)); err != nil {
				return err
			}
		}
		if len(retry) > 0 {
			if _, err = s.db.ExecContext(ctx, `UPDATE conversation_objects SET purge_after=now()+interval '5 minutes' WHERE turn_id IS NULL AND object_name=ANY($1::text[])`, pq.Array(retry)); err != nil {
				return err
			}
		}
		names = names[len(removed)+len(retry):]
	}
	if failures > 0 {
		return errors.New("history object cleanup pending")
	}
	return nil
}
