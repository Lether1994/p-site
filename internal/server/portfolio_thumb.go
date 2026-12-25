package server

import (
	"bytes"
	"image"
	"image/color"
	_ "image/gif"
	"image/jpeg"
	_ "image/png"
	"math"
	"os"
	"path/filepath"
	"strings"
)

const (
	portfolioThumbW = 800
	portfolioThumbH = 450
)

// autoCoverFromImage generates a 16:9 JPEG thumbnail (<id>-cover.jpg) for an
// uploaded image using only the standard library. WebP (unsupported by the
// stdlib decoder) returns nil; the admin UI backfills those via canvas.
func (s *portfolioStore) autoCoverFromImage(itemID, stored string) *PortfolioFile {
	ext := strings.ToLower(filepath.Ext(stored))
	switch ext {
	case ".jpg", ".jpeg", ".png", ".gif":
	default:
		return nil
	}
	srcPath := filepath.Join(s.files, filepath.Base(stored))
	f, err := os.Open(srcPath)
	if err != nil {
		return nil
	}
	img, _, err := image.Decode(f)
	_ = f.Close()
	if err != nil {
		return nil
	}
	thumb := cropResize16x9(img, portfolioThumbW, portfolioThumbH)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, thumb, &jpeg.Options{Quality: 82}); err != nil {
		return nil
	}
	storedName := itemID + "-cover.jpg"
	if err := writeFileAtomic(filepath.Join(s.files, storedName), buf.Bytes(), 0o600); err != nil {
		return nil
	}
	return &PortfolioFile{Stored: storedName, Orig: "thumbnail.jpg", Size: int64(buf.Len()), Kind: "image"}
}

// cropResize16x9 center-crops img to 16:9 and scales it to tw x th using
// bilinear sampling.
func cropResize16x9(img image.Image, tw, th int) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	dst := image.NewRGBA(image.Rect(0, 0, tw, th))
	if w <= 0 || h <= 0 {
		return dst
	}
	srcRatio := float64(w) / float64(h)
	dstRatio := float64(tw) / float64(th)
	var cropW, cropH int
	if srcRatio > dstRatio {
		cropH = h
		cropW = int(math.Round(float64(h) * dstRatio))
	} else {
		cropW = w
		cropH = int(math.Round(float64(w) / dstRatio))
	}
	if cropW < 1 {
		cropW = 1
	}
	if cropH < 1 {
		cropH = 1
	}
	x0 := b.Min.X + (w-cropW)/2
	y0 := b.Min.Y + (h-cropH)/2

	sample := func(x, y int, out *color.NRGBA) {
		if x < 0 {
			x = 0
		} else if x >= cropW {
			x = cropW - 1
		}
		if y < 0 {
			y = 0
		} else if y >= cropH {
			y = cropH - 1
		}
		c := color.NRGBAModel.Convert(img.At(x0+x, y0+y)).(color.NRGBA)
		*out = c
	}
	var c00, c10, c01, c11 color.NRGBA
	for y := 0; y < th; y++ {
		sy := (float64(y)+0.5)*float64(cropH)/float64(th) - 0.5
		iy := int(math.Floor(sy))
		fy := sy - float64(iy)
		if iy < 0 {
			iy = 0
			fy = 0
		}
		if iy >= cropH-1 {
			iy = cropH - 1
			fy = 0
		}
		for x := 0; x < tw; x++ {
			sx := (float64(x)+0.5)*float64(cropW)/float64(tw) - 0.5
			ix := int(math.Floor(sx))
			fx := sx - float64(ix)
			if ix < 0 {
				ix = 0
				fx = 0
			}
			if ix >= cropW-1 {
				ix = cropW - 1
				fx = 0
			}
			if fy == 0 {
				sample(ix, iy, &c00)
				sample(ix+1, iy, &c10)
				c01 = c00
				c11 = c10
			} else if fx == 0 {
				sample(ix, iy, &c00)
				sample(ix, iy+1, &c01)
				c10 = c00
				c11 = c01
			} else {
				sample(ix, iy, &c00)
				sample(ix+1, iy, &c10)
				sample(ix, iy+1, &c01)
				sample(ix+1, iy+1, &c11)
			}
			blend := func(a, b, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(b)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				v := top*(1-fy) + bot*fy
				if v < 0 {
					v = 0
				} else if v > 255 {
					v = 255
				}
				return uint8(math.Round(v))
			}
			// Composite alpha over a white page background.
			alpha := blend(c00.A, c10.A, c01.A, c11.A)
			comp := func(ch uint8) uint8 {
				a := float64(alpha) / 255.0
				return uint8(math.Round(float64(ch)*a + 255*(1-a)))
			}
			i := dst.PixOffset(x, y)
			dst.Pix[i] = comp(blend(c00.R, c10.R, c01.R, c11.R))
			dst.Pix[i+1] = comp(blend(c00.G, c10.G, c01.G, c11.G))
			dst.Pix[i+2] = comp(blend(c00.B, c10.B, c01.B, c11.B))
			dst.Pix[i+3] = 255
		}
	}
	return dst
}
