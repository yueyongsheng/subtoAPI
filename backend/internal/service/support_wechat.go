package service

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"regexp"
	"time"

	infraerrors "github.com/Wei-Shaw/sub2api/internal/pkg/errors"
	"github.com/makiuchi-d/gozxing"
	"github.com/makiuchi-d/gozxing/qrcode"
)

const (
	SettingKeySupportWeChat = "support_wechat_group_qr"
	MaxSupportQRBytes       = 2 << 20
)

var (
	supportGroupInvite   = regexp.MustCompile(`^https?://weixin.qq.com/g/[A-Za-z0-9_-]+$`)
	supportZone          = time.FixedZone("UTC+8", 8*60*60)
	errSupportQRConflict = infraerrors.Conflict("SUPPORT_QR_CONFLICT", "The QR code has changed. Reload before saving.")
	errSupportQRImage    = infraerrors.BadRequest("SUPPORT_QR_INVALID", "Please choose a PNG or JPEG with a WeChat group invitation QR code.")
	errSupportQRDate     = infraerrors.BadRequest("SUPPORT_QR_DATE", "The expiry date must be in the future (UTC+8).")
)

// ExpiresOn is the first day on which the invitation must be hidden (UTC+8).
type SupportQRImage struct {
	Image     []byte `json:"image"`
	MIME      string `json:"mime"`
	ExpiresOn string `json:"expires_on"`
}

type SupportQRHistory struct {
	Revision uint64          `json:"revision"`
	Current  *SupportQRImage `json:"current"`
	Previous *SupportQRImage `json:"previous"`
}

// A distinct response type prevents previous and expired invitations reaching customers.
type SupportQRView struct {
	Current    *SupportQRImage `json:"current"`
	Expired    bool            `json:"expired"`
	ServerTime time.Time       `json:"server_time"`
}

type SupportQRAdminView struct {
	SupportQRHistory
	ServerTime time.Time `json:"server_time"`
}

type supportQRWriter interface {
	CompareAndSwapSupportQR(ctx context.Context, before, after string) (bool, error)
}

func (s *SettingService) readSupportQR(ctx context.Context) (SupportQRHistory, string, error) {
	var history SupportQRHistory
	raw, err := s.settingRepo.GetValue(ctx, SettingKeySupportWeChat)
	if errors.Is(err, ErrSettingNotFound) {
		return history, "", nil
	}
	if err != nil {
		return history, "", err
	}
	if err = json.Unmarshal([]byte(raw), &history); err != nil {
		return SupportQRHistory{}, "", errors.New("invalid support QR record")
	}
	return history, raw, nil
}

func (h SupportQRHistory) visibleAt(now time.Time) SupportQRView {
	view := SupportQRView{ServerTime: now.In(supportZone)}
	if h.Current != nil {
		until, err := time.ParseInLocation(time.DateOnly, h.Current.ExpiresOn, supportZone)
		if err == nil && now.Before(until) {
			view.Current = h.Current
		} else {
			view.Expired = true
		}
	}
	return view
}

func (s *SettingService) GetSupportQR(ctx context.Context) (SupportQRView, error) {
	history, _, err := s.readSupportQR(ctx)
	return history.visibleAt(time.Now()), err
}

func (s *SettingService) GetSupportQRAdmin(ctx context.Context) (SupportQRAdminView, error) {
	h, _, err := s.readSupportQR(ctx)
	return SupportQRAdminView{h, time.Now().In(supportZone)}, err
}

func supportQRType(data []byte) (string, error) {
	if len(data) == 0 || len(data) > MaxSupportQRBytes {
		return "", errSupportQRImage
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "png" && format != "jpeg") || cfg.Width > 8192 || cfg.Height > 8192 || cfg.Width*cfg.Height > 8000000 {
		return "", errSupportQRImage
	}
	img, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return "", errSupportQRImage
	}
	// WeChat also exports dark cards with light modules. Never fetch or log the invitation URL.
	source := gozxing.NewLuminanceSourceFromImage(img)
	for _, ls := range []gozxing.LuminanceSource{source.Invert(), source} {
		bitmap, err := gozxing.NewBinaryBitmap(gozxing.NewHybridBinarizer(ls))
		if err != nil {
			continue
		}
		result, err := qrcode.NewQRCodeReader().Decode(bitmap, map[gozxing.DecodeHintType]interface{}{gozxing.DecodeHintType_TRY_HARDER: true})
		if err == nil && supportGroupInvite.MatchString(result.GetText()) {
			return "image/" + format, nil
		}
	}
	return "", errSupportQRImage
}

func (s *SettingService) PublishSupportQR(ctx context.Context, revision uint64, data []byte, expiresOn string) (SupportQRAdminView, error) {
	until, err := time.ParseInLocation(time.DateOnly, expiresOn, supportZone)
	if err != nil || !time.Now().Before(until) {
		return SupportQRAdminView{}, errSupportQRDate
	}
	mime, err := supportQRType(data)
	if err != nil {
		return SupportQRAdminView{}, err
	}
	return s.changeSupportQR(ctx, revision, &SupportQRImage{Image: data, MIME: mime, ExpiresOn: expiresOn})
}

func (s *SettingService) RestoreSupportQR(ctx context.Context, revision uint64) (SupportQRAdminView, error) {
	return s.changeSupportQR(ctx, revision, nil)
}

func (s *SettingService) changeSupportQR(ctx context.Context, revision uint64, next *SupportQRImage) (SupportQRAdminView, error) {
	var empty SupportQRAdminView
	h, raw, err := s.readSupportQR(ctx)
	if err != nil {
		return empty, err
	}
	if revision != h.Revision {
		return empty, errSupportQRConflict
	}
	if next == nil {
		if h.Previous == nil {
			return empty, infraerrors.BadRequest("SUPPORT_QR_NO_HISTORY", "No previous QR code.")
		}
		// Keep the original expiry on restore. An expired rollback leaves only the fallback contacts visible.
		next = h.Previous
	}
	h = SupportQRHistory{Revision: h.Revision + 1, Current: next, Previous: h.Current}
	encoded, err := json.Marshal(h)
	if err != nil {
		return empty, err
	}
	writer, ok := s.settingRepo.(supportQRWriter)
	if !ok {
		return empty, errors.New("support QR storage unavailable")
	}
	saved, err := writer.CompareAndSwapSupportQR(ctx, raw, string(encoded))
	if err != nil {
		return empty, err
	}
	if !saved {
		return empty, errSupportQRConflict
	}
	return SupportQRAdminView{h, time.Now().In(supportZone)}, nil
}
