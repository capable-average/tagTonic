package tags

import (
	"bytes"
	"fmt"
	"image"
	"image/jpeg"
	"image/png"

	"github.com/h2non/filetype"
	"golang.org/x/image/draw"
)

const (
	MaxArtworkBytes     = 5 * 1024 * 1024 // 5MB
	MaxArtworkDimension = 8000
	MaxArtworkPixels    = 64_000_000
)

// ValidateArtwork verifies that data is a non-empty JPEG or PNG image within
// byte, dimension, and pixel limits.
func ValidateArtwork(data []byte) error {
	if len(data) == 0 {
		return fmt.Errorf("artwork is empty")
	}
	if len(data) > MaxArtworkBytes {
		return fmt.Errorf("artwork exceeds %d bytes", MaxArtworkBytes)
	}
	kind, err := filetype.Match(data)
	if err != nil {
		return fmt.Errorf("failed to determine file type: %w", err)
	}
	if kind.Extension != "jpg" && kind.Extension != "jpeg" && kind.Extension != "png" {
		return fmt.Errorf("unsupported artwork format: %s (expected jpg or png)", kind.Extension)
	}

	return validateImageDimensions(data)
}

func validateImageDimensions(data []byte) error {
	cfg, _, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return fmt.Errorf("failed to decode image header: %w", err)
	}
	if cfg.Width <= 0 || cfg.Height <= 0 {
		return fmt.Errorf("invalid image dimensions: %dx%d", cfg.Width, cfg.Height)
	}
	if cfg.Width > MaxArtworkDimension || cfg.Height > MaxArtworkDimension {
		return fmt.Errorf("image dimensions %dx%d exceed maximum %dx%d", cfg.Width, cfg.Height, MaxArtworkDimension, MaxArtworkDimension)
	}
	if int64(cfg.Width)*int64(cfg.Height) > MaxArtworkPixels {
		return fmt.Errorf("image pixel count %d exceeds maximum %d", int64(cfg.Width)*int64(cfg.Height), MaxArtworkPixels)
	}
	return nil
}

// ResizeArtwork scales data proportionally so neither dimension exceeds
// maxWidth/maxHeight, returning the original slice if already within bounds.
func ResizeArtwork(data []byte, maxWidth, maxHeight int) ([]byte, error) {
	if err := validateImageDimensions(data); err != nil {
		return nil, err
	}

	img, format, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, fmt.Errorf("failed to decode image: %w", err)
	}

	bounds := img.Bounds()
	width := bounds.Dx()
	height := bounds.Dy()

	if width <= maxWidth && height <= maxHeight {
		return data, nil
	}

	ratio := float64(width) / float64(height)
	var newWidth, newHeight int

	if ratio > 1 {
		newWidth = maxWidth
		newHeight = int(float64(maxWidth) / ratio)
	} else {
		newHeight = maxHeight
		newWidth = int(float64(maxHeight) * ratio)
	}
	if newWidth < 1 {
		newWidth = 1
	}
	if newHeight < 1 {
		newHeight = 1
	}

	resized := image.NewRGBA(image.Rect(0, 0, newWidth, newHeight))
	draw.CatmullRom.Scale(resized, resized.Bounds(), img, bounds, draw.Over, nil)

	var buf bytes.Buffer
	switch format {
	case "jpeg":
		err = jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 90})
	case "png":
		err = png.Encode(&buf, resized)
	default:
		err = jpeg.Encode(&buf, resized, &jpeg.Options{Quality: 90})
	}

	if err != nil {
		return nil, fmt.Errorf("failed to encode resized image: %w", err)
	}

	return buf.Bytes(), nil
}

// PrepareArtwork validates artwork bytes and resizes them when enableResize is true.
func PrepareArtwork(data []byte, maxSize int, enableResize bool) ([]byte, error) {
	if err := ValidateArtwork(data); err != nil {
		return nil, err
	}
	if !enableResize {
		return data, nil
	}
	if maxSize <= 0 {
		maxSize = 500
	}
	return ResizeArtwork(data, maxSize, maxSize)
}

// DetectArtworkMIME returns "image/jpeg" or "image/png" based on image bytes.
func DetectArtworkMIME(data []byte) string {
	kind, _ := filetype.Match(data)
	switch kind.Extension {
	case "jpg", "jpeg":
		return "image/jpeg"
	case "png":
		return "image/png"
	default:
		return "image/jpeg"
	}
}
