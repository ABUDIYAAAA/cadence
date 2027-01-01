package media

import (
	"bytes"
	"errors"
	"fmt"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"

	"github.com/HugoSmits86/nativewebp"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

const (
	MaxUploadBytes  = 10 << 20   // 10 MiB
	MaxLogoDim      = 1024       // Cap longest logo side at 1024px
	MaxBannerDim    = 1920       // Cap longest banner side at 1920px
	MaxSourceDim    = 4096       // Reject source images wider/taller than 4096px before decoding
	MaxSourcePixels = 16_777_216 // 4096 * 4096 max decoded pixel count
)

var (
	ErrUnsupportedImage = errors.New("media: unsupported or corrupt image")
)

// ConvertToWebP decodes a JPEG, PNG, or WebP image from r, downscales it proportionally
// if either dimension exceeds maxDim, and encodes it as WebP using pure-Go nativewebp.
func ConvertToWebP(r io.Reader, maxDim int) ([]byte, error) {
	if maxDim <= 0 {
		maxDim = MaxLogoDim
	}

	limited := io.LimitReader(r, MaxUploadBytes+1)
	raw, err := io.ReadAll(limited)
	if err != nil {
		return nil, fmt.Errorf("read image: %w", err)
	}
	if len(raw) == 0 || len(raw) > MaxUploadBytes {
		return nil, ErrUnsupportedImage
	}

	cfg, _, err := image.DecodeConfig(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupportedImage, err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 || cfg.Width > MaxSourceDim || cfg.Height > MaxSourceDim || int64(cfg.Width)*int64(cfg.Height) > MaxSourcePixels {
		return nil, fmt.Errorf("%w: image dimensions %dx%d exceed maximum allowed", ErrUnsupportedImage, cfg.Width, cfg.Height)
	}

	src, _, err := image.Decode(bytes.NewReader(raw))
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrUnsupportedImage, err)
	}

	dst := resizeIfNeeded(src, maxDim)

	var out bytes.Buffer
	if err := nativewebp.Encode(&out, dst, nil); err != nil {
		return nil, fmt.Errorf("encode webp: %w", err)
	}
	return out.Bytes(), nil
}

func resizeIfNeeded(src image.Image, maxDim int) image.Image {
	bounds := src.Bounds()
	w, h := bounds.Dx(), bounds.Dy()
	if w <= 0 || h <= 0 || (w <= maxDim && h <= maxDim) {
		return src
	}

	var newW, newH int
	if w >= h {
		newW = maxDim
		newH = max(1, h*maxDim/w)
	} else {
		newH = maxDim
		newW = max(1, w*maxDim/h)
	}

	dst := image.NewNRGBA(image.Rect(0, 0, newW, newH))
	draw.CatmullRom.Scale(dst, dst.Bounds(), src, bounds, draw.Over, nil)
	return dst
}
