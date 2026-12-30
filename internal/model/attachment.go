package model

import (
	"bytes"
	"errors"
	"image"
	"image/jpeg"
	"image/png"
	"math"

	"github.com/disintegration/imaging"
	"golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

// promptSize follows Codex's 32px patch grid. Limit the long edge first,
// then round down to whole patches so partial edge tiles fit the budget.
func promptSize(w, h int, original bool) (int, int) {
	edge, patches := 2048, 2500
	if original {
		edge, patches = 6000, 10000
	}
	if longest := max(w, h); longest > edge {
		scale := float64(edge) / float64(longest)
		w = max(1, int(math.Round(float64(w)*scale)))
		h = max(1, int(math.Round(float64(h)*scale)))
	}
	if ((w+31)/32)*((h+31)/32) <= patches {
		return w, h
	}
	x, y := float64(w), float64(h)
	scale := math.Sqrt(float64(patches) * 32 * 32 / (x * y))
	scale = min(math.Floor(x*scale/32)*32/x, math.Floor(y*scale/32)*32/y)
	return max(1, int(x*scale)), max(1, int(y*scale))
}

func Prepare(b []byte, limit int) ([]byte, error) {
	return prepareImage(b, limit, false)
}

func prepareImage(b []byte, limit int, originalDetail bool) ([]byte, error) {
	resize, err := planResize(b, limit, originalDetail)
	if err != nil {
		return nil, err
	}
	if resize == nil {
		return b, nil
	}
	return resize()
}

// PlanResize checks the prompt budget without decoding pixels. A nil function
// means the original bytes are ready. Otherwise keep b immutable until it runs.
func PlanResize(b []byte, limit int) (func() ([]byte, error), error) {
	return planResize(b, limit, false)
}

func planResize(b []byte, limit int, originalDetail bool) (func() ([]byte, error), error) {
	if len(b) > ImageMax {
		return nil, errors.New("too large · limit 20 MB")
	}
	if MIME(b) == "" {
		return nil, errors.New("not a valid image")
	}
	if limit <= 0 || limit > 4000000 {
		limit = 4000000
	}
	size, kind, err := image.DecodeConfig(bytes.NewReader(b))
	if err != nil {
		// Keep the legacy pass-through for malformed PNG data, not
		// unsupported variants whose dimensions we cannot budget.
		var unsupported png.UnsupportedError
		if len(b) <= limit && kind == "png" && !errors.As(err, &unsupported) {
			return nil, nil
		}
		return nil, err
	}
	targetW, targetH := promptSize(size.Width, size.Height, originalDetail)
	if len(b) <= limit && targetW == size.Width && targetH == size.Height {
		return nil, nil
	}
	if limit < 1024 {
		return nil, errors.New("too large")
	}
	if int64(size.Width)*int64(size.Height) > 40000000 {
		return nil, errors.New("too many pixels · limit 40 MP")
	}
	return func() ([]byte, error) {
		return resizeImage(b, kind, targetW, targetH, limit, originalDetail)
	}, nil
}

func resizeImage(b []byte, kind string, targetW, targetH, limit int, originalDetail bool) ([]byte, error) {
	var original image.Image
	var err error
	if kind == "jpeg" {
		// Re-encoding strips EXIF. Apply its orientation before scaling.
		original, err = imaging.Decode(bytes.NewReader(b), imaging.AutoOrientation(true))
		if err == nil {
			bounds := original.Bounds()
			targetW, targetH = promptSize(bounds.Dx(), bounds.Dy(), originalDetail)
		}
	} else {
		original, _, err = image.Decode(bytes.NewReader(b))
	}
	if err != nil {
		return nil, err
	}
	scale := 1.0
	for range 8 {
		w := max(1, int(math.Round(float64(targetW)*scale)))
		h := max(1, int(math.Round(float64(targetH)*scale)))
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
