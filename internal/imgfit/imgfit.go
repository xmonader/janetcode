// Package imgfit shrinks large images before they are sent to a model: the
// longest side is capped at MaxSide, and data still over the byte cap is
// re-encoded as JPEG at falling quality.
package imgfit

import (
	"bytes"
	"encoding/base64"
	"errors"
	"image"
	"image/color"
	"image/draw"
	_ "image/gif" // decoders
	"image/jpeg"
	"image/png"

	"github.com/xmonader/janetcode/internal/llm"
)

const (
	// MaxSide is the longest side, in pixels, an image keeps.
	MaxSide = 1540
	// MaxBytes is the encoded size cap.
	MaxBytes = 5 << 20
	// maxPixels refuses to decode anything larger: a small file can
	// declare huge dimensions and decoding it would take gigabytes.
	maxPixels = 64 << 20
	// Note replaces an image that cannot be shrunk under the limit.
	Note = "[image omitted: it could not be shrunk under the limit; crop or convert it]"
)

// ErrTooLarge means the image could not be brought under MaxBytes.
var ErrTooLarge = errors.New("image could not be shrunk under the limit")

// Fit returns data unchanged when it already fits. Otherwise it downscales
// and re-encodes. Formats Go cannot decode pass through when under MaxBytes
// and return ErrTooLarge otherwise.
func Fit(data []byte, mime string) ([]byte, string, error) {
	passOrFail := func() ([]byte, string, error) {
		if len(data) <= MaxBytes {
			return data, mime, nil
		}
		return nil, mime, ErrTooLarge
	}
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil {
		return passOrFail()
	}
	if max(cfg.Width, cfg.Height) <= MaxSide && len(data) <= MaxBytes {
		return data, mime, nil
	}
	if cfg.Width*cfg.Height > maxPixels {
		return passOrFail()
	}
	src, _, err := image.Decode(bytes.NewReader(data))
	if err != nil {
		return passOrFail()
	}
	src = scale(src, MaxSide)
	if format == "png" || format == "gif" {
		var buf bytes.Buffer
		if png.Encode(&buf, src) == nil && buf.Len() <= MaxBytes {
			return buf.Bytes(), "image/png", nil
		}
	}
	flat := flatten(src)
	for _, q := range []int{85, 70, 55, 40} {
		var buf bytes.Buffer
		if jpeg.Encode(&buf, flat, &jpeg.Options{Quality: q}) == nil && buf.Len() <= MaxBytes {
			return buf.Bytes(), "image/jpeg", nil
		}
	}
	return nil, mime, ErrTooLarge
}

// FitBlock fits a base64 image block. ok is false when the image cannot be
// brought under the limit and should be replaced by Note. A block whose data
// is not valid base64 is returned unchanged.
func FitBlock(b llm.Block) (llm.Block, bool) {
	raw, err := base64.StdEncoding.DecodeString(b.Data)
	if err != nil {
		return b, true
	}
	fit, mime, err := Fit(raw, b.MediaType)
	if err != nil {
		return b, false
	}
	if len(fit) != len(raw) || mime != b.MediaType {
		b.Data, b.MediaType = base64.StdEncoding.EncodeToString(fit), mime
	}
	return b, true
}

// flatten composites onto white, since JPEG has no alpha.
func flatten(src image.Image) image.Image {
	b := src.Bounds()
	dst := image.NewRGBA(b)
	draw.Draw(dst, b, image.NewUniform(color.White), image.Point{}, draw.Src)
	draw.Draw(dst, b, src, b.Min, draw.Over)
	return dst
}

// scale box-averages src down so its longest side is at most side.
func scale(src image.Image, side int) image.Image {
	b := src.Bounds()
	w, h := b.Dx(), b.Dy()
	if max(w, h) <= side {
		return src
	}
	nw, nh := side, side
	if w >= h {
		nh = max(1, h*side/w)
	} else {
		nw = max(1, w*side/h)
	}
	dst := image.NewNRGBA64(image.Rect(0, 0, nw, nh))
	for y := 0; y < nh; y++ {
		y0, y1 := y*h/nh, (y+1)*h/nh
		if y1 <= y0 {
			y1 = y0 + 1
		}
		for x := 0; x < nw; x++ {
			x0, x1 := x*w/nw, (x+1)*w/nw
			if x1 <= x0 {
				x1 = x0 + 1
			}
			var r, g, bl, a, n uint64
			for yy := y0; yy < y1; yy++ {
				for xx := x0; xx < x1; xx++ {
					pr, pg, pb, pa := src.At(b.Min.X+xx, b.Min.Y+yy).RGBA()
					r += uint64(pr)
					g += uint64(pg)
					bl += uint64(pb)
					a += uint64(pa)
					n++
				}
			}
			// RGBA() is premultiplied; NRGBA64 wants straight alpha.
			var c color.NRGBA64
			if a > 0 {
				c = color.NRGBA64{R: uint16(r * 0xffff / a), G: uint16(g * 0xffff / a), B: uint16(bl * 0xffff / a), A: uint16(a / n)}
			}
			dst.SetNRGBA64(x, y, c)
		}
	}
	return dst
}
