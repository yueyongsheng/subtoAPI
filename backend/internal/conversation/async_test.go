package conversation

import (
	"context"
	"github.com/stretchr/testify/require"
	"strconv"
	"testing"
	"time"
)

type delayedBucket struct {
	*memoryStore
	entered chan struct{}
	release chan struct{}
}

func (b delayedBucket) put(ctx context.Context, n string, v []byte) error {
	select {
	case b.entered <- struct{}{}:
	default:
	}
	select {
	case <-b.release:
		return b.memoryStore.put(ctx, n, v)
	case <-ctx.Done():
		return ctx.Err()
	}
}
func TestPostgresSlowArchiveDoesNotBlockIngress(t *testing.T) {
	s, m := isolated(t)
	b := delayedBucket{m, make(chan struct{}, 1), make(chan struct{})}
	s.bucket = b
	s.start()
	defer s.Close()
	ctx := t.Context()
	submit := func(id string) {
		tap := s.Begin(1, 11, "session", []byte(question), time.Now().Add(time.Millisecond))
		require.NotNil(t, tap)
		tap.Observe([]byte(stream("visible")))
		tap.Finish()(id)
	}
	submit("blocked")
	select {
	case <-b.entered:
	case <-time.After(3 * time.Second):
		t.Fatal("storage not reached")
	}
	for i := 0; i < cap(s.queue); i++ {
		submit(strconv.Itoa(i))
	}
	for range 2 {
		require.Nil(t, s.Begin(1, 11, "session", []byte(question), time.Now()))
	}
	require.Len(t, s.queue, cap(s.queue))
	require.EqualValues(t, 2, s.dropped.Load())
	require.Less(t, s.queued.Load(), int64(queueLimit))
	p, err := s.Policy(ctx, 1, false)
	require.NoError(t, err)
	require.NotEmpty(t, p.Keys[0].Issue)
	require.Empty(t, p.Keys[1].Issue)
	require.NoError(t, s.Recording(ctx, 1, 11, p.Keys[0].Generation, false, false))
	close(b.release)
	require.Eventually(t, func() bool { return s.queued.Load() == 0 }, 3*time.Second, time.Millisecond*5)
	page, err := s.Search(ctx, 1, day(11))
	require.NoError(t, err)
	require.Empty(t, page.Items)
}
func TestPostgresSearchScopeAndQuotaRelease(t *testing.T) {
	s, _ := isolated(t)
	ctx := t.Context()
	f := day(11)
	for i := 0; i < 51; i++ {
		a := collect(t, s, 11, "thread", question, stream("yes"), strconv.Itoa(i))
		require.NoError(t, s.store(ctx, a))
	}
	f.Keyword = "yes"
	_, err := s.Search(ctx, 1, f)
	require.ErrorIs(t, err, ErrNarrow)
	f.Keyword = ""
	page, err := s.Search(ctx, 1, f)
	require.NoError(t, err)
	require.Equal(t, 51, page.Items[0].Pending)
	require.Zero(t, page.Cost)
	p, err := s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Positive(t, p.Used)
	require.NoError(t, s.AdminDelete(ctx, testAdmin, 1, 11, previewThread(t, s, 11, page.Items[0].Thread)))
	p, err = s.Policy(ctx, 1, true)
	require.NoError(t, err)
	require.Zero(t, p.Used)
	f.FromTime = "16:30"
	f.ToTime = "16:30"
	a, b, e := f.bounds()
	require.NoError(t, e)
	require.Equal(t, time.Minute, b.Sub(a))
	f.ToTime = "07:00"
	_, _, e = f.bounds()
	require.ErrorIs(t, e, ErrInvalid)
}
