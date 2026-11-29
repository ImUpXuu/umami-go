package httpapi

import (
	"bytes"
	"encoding/base64"
	"image/png"

	"github.com/boombuler/barcode"
	"github.com/boombuler/barcode/qr"
)

// qrDataURL renders the otpauth URI as a PNG data URL (the reference uses
// qrcode.toDataURL(uri, {errorCorrectionLevel:'H'})).
func qrDataURL(uri string) (string, error) {
	code, err := qr.Encode(uri, qr.H, qr.Unicode)
	if err != nil {
		return "", err
	}
	scaled, err := barcode.Scale(code, 256, 256)
	if err != nil {
		return "", err
	}
	var buf bytes.Buffer
	if err := png.Encode(&buf, scaled); err != nil {
		return "", err
	}
	return "data:image/png;base64," + base64.StdEncoding.EncodeToString(buf.Bytes()), nil
}
