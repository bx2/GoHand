package model

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// Prepare only decodes attachments which cannot be sent verbatim.
func Prepare(b []byte, limit int) ([]byte, error) {
	if len(b) > ImageMax {
		return nil, errors.New("too large · limit 20 MB")
	}
	if MIME(b) == "" {
		return nil, errors.New("not a valid image")
	}
	if limit <= 0 || limit > 4000000 {
		limit = 4000000
	}
	if len(b) <= limit {
		return b, nil
	}
	if limit < 1024 {
		return nil, errors.New("too large")
	}
	size, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	if int64(size.Width)*int64(size.Height) > 40000000 {
		return nil, errors.New("too many pixels · limit 40 MP")
	}
	original, _, err := image.Decode(bytes.NewReader(b))
	if err != nil {
		return nil, err
	}
	scale := min(1., 4096./float64(max(size.Width, size.Height)))
	for range 8 {
		w := max(1, int(math.Round(float64(size.Width)*scale)))
		h := max(1, int(math.Round(float64(size.Height)*scale)))
		dst := image.NewRGBA(image.Rect(0, 0, w, h))
		draw.CatmullRom.Scale(dst, dst.Bounds(), original, original.Bounds(), draw.Src, nil)
		var out bytes.Buffer
		if kind == "jpeg" {
			err = jpeg.Encode(&out, dst, &jpeg.Options{Quality: 90})
		} else {
			err = png.Encode(&out, dst)
		}
		if err != nil {
			return nil, err
		}
		if out.Len() <= limit {
			return out.Bytes(), nil
		}
		scale *= min(.9, math.Sqrt(float64(limit)/float64(out.Len()))*.96)
	}
	return nil, errors.New("too large after resizing")
}
