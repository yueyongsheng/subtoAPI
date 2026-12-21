package service

import (
	"bytes"
	"context"
	"encoding/json"
	"image/jpeg"
	"image/png"
	"testing"
	"time"

	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
	"github.com/stretchr/testify/require"
)

type supportQRRepo struct {
	SettingRepository
	value string
	race  bool
}

func (r *supportQRRepo) GetValue(_ context.Context, key string) (string, error) {
	if key != SettingKeySupportWeChat || r.value == "" {
		return "", ErrSettingNotFound
	}
	return r.value, nil
}
func (r *supportQRRepo) CompareAndSwapSupportQR(_ context.Context, before, after string) (bool, error) {
	if r.race || before != r.value {
		return false, nil
	}
	r.value = after
	return true, nil
}
func supportTestImage(t *testing.T, content string, dark bool) []byte {
	t.Helper()
	code, err := qrcode.NewQRCodeWriter().EncodeWithoutHint(content, gozxing.BarcodeFormat_QR_CODE, 280, 280)
	require.NoError(t, err)
	var data bytes.Buffer
	if dark {
		for x := 0; x < code.GetWidth(); x++ {
			for y := 0; y < code.GetHeight(); y++ {
				code.Flip(x, y)
			}
		}
		require.NoError(t, jpeg.Encode(&data, code, nil))
	} else {
		require.NoError(t, png.Encode(&data, code))
	}
	return data.Bytes()
}
func TestSupportQRVersions(t *testing.T) {
	ctx := context.Background()
	repo := &supportQRRepo{}
	s := NewSettingService(repo, nil)
	view, err := s.GetSupportQR(ctx)
	require.NoError(t, err)
	require.Nil(t, view.Current)
	require.False(t, view.Expired)
	_, err = s.RestoreSupportQR(ctx, 0)
	require.Error(t, err)
	first := supportTestImage(t, "https://weixin.qq.com/g/fixture_first", true)
	second := supportTestImage(t, "https://weixin.qq.com/g/fixture_second", false)
	date := time.Now().In(supportZone).AddDate(0, 0, 7).Format(time.DateOnly)
	v1, err := s.PublishSupportQR(ctx, 0, first, date)
	require.NoError(t, err)
	require.Equal(t, "image/jpeg", v1.Current.MIME)
	require.Nil(t, v1.Previous)
	v2, err := s.PublishSupportQR(ctx, 1, second, date)
	require.NoError(t, err)
	require.Equal(t, "image/png", v2.Current.MIME)
	require.Equal(t, v1.Current, v2.Previous)
	reloaded := NewSettingService(repo, nil)
	customer, err := reloaded.GetSupportQR(ctx)
	require.NoError(t, err)
	require.Equal(t, v2.Current, customer.Current)
	body, err := json.Marshal(customer)
	require.NoError(t, err)
	require.NotContains(t, string(body), "previous")
	require.NotContains(t, string(body), "revision")
	_, err = s.RestoreSupportQR(ctx, 1)
	require.ErrorIs(t, err, errSupportQRConflict)
	repo.race = true
	_, err = s.RestoreSupportQR(ctx, 2)
	require.ErrorIs(t, err, errSupportQRConflict)
	repo.race = false
	restored, err := s.RestoreSupportQR(ctx, 2)
	require.NoError(t, err)
	require.Equal(t, uint64(3), restored.Revision)
	require.Equal(t, v1.Current, restored.Current)
	require.Equal(t, v2.Current, restored.Previous)
}
func TestSupportQRExpiry(t *testing.T) {
	q := &SupportQRImage{Image: []byte("expired"), ExpiresOn: "2026-12-28"}
	h := SupportQRHistory{Current: q, Previous: &SupportQRImage{Image: []byte("private")}}
	midnight := time.Date(2026, 12, 27, 16, 0, 0, 0, time.UTC)
	require.Equal(t, q, h.visibleAt(midnight.Add(-time.Nanosecond)).Current)
	for _, when := range []time.Time{midnight, midnight.Add(time.Hour)} {
		v := h.visibleAt(when)
		require.True(t, v.Expired)
		require.Nil(t, v.Current)
	}
	h.Previous.ExpiresOn = "2000-01-01"
	saved, err := json.Marshal(h)
	require.NoError(t, err)
	ctx := context.Background()
	s := NewSettingService(&supportQRRepo{value: string(saved)}, nil)
	admin, err := s.RestoreSupportQR(ctx, 0)
	require.NoError(t, err)
	require.Equal(t, "2000-01-01", admin.Current.ExpiresOn)
	v, err := s.GetSupportQR(ctx)
	require.NoError(t, err)
	require.True(t, v.Expired)
	require.Nil(t, v.Current)
}
func TestSupportQRRejectBeforeWrite(t *testing.T) {
	ctx := context.Background()
	repo := &supportQRRepo{}
	s := NewSettingService(repo, nil)
	date := time.Now().In(supportZone).AddDate(0, 0, 7).Format(time.DateOnly)
	for _, bad := range []string{"2000-01-01", "2027-02-30", "", time.Now().In(supportZone).Format(time.DateOnly)} {
		_, err := s.PublishSupportQR(ctx, 0, nil, bad)
		require.ErrorIs(t, err, errSupportQRDate)
	}
	for _, bad := range [][]byte{nil, []byte("not an image"), make([]byte, MaxSupportQRBytes+1), supportTestImage(t, "https://weixin.qq.com.evil.invalid/g/fixture", false), supportTestImage(t, "https://weixin.qq.com/r/personal", true)} {
		_, err := s.PublishSupportQR(ctx, 0, bad, date)
		require.ErrorIs(t, err, errSupportQRImage)
	}
	require.Empty(t, repo.value)
}
