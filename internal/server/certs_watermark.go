package server

import (
	"bytes"
	_ "embed"
	"image"
	"image/color"
	"image/jpeg"
	"math"
	"os"
	"path/filepath"
	"strings"
	"sync"

	gdraw "golang.org/x/image/draw"
	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/f64"
	"golang.org/x/image/math/fixed"
)

// Built-in watermark fonts (all SIL Open Font License 1.1), each subset to
// ASCII + GB2312 + common punctuation so they can be embedded in the binary:
//   - certwm_font.ttf        Noto Sans SC  (思源黑体, wght 600)
//   - certwm_font_serif.ttf  Noto Serif SC (思源宋体, wght 600)
//   - certwm_font_kai.ttf    LXGW WenKai   (霞鹜文楷, Regular)
//
//go:embed certwm_font.ttf
var certwmFontSans []byte

//go:embed certwm_font_serif.ttf
var certwmFontSerif []byte

//go:embed certwm_font_kai.ttf
var certwmFontKai []byte

// certwmFontBytes is kept as the default (sans) built-in font bytes.
var certwmFontBytes = certwmFontSans

type certBuiltinFont struct {
	ID    string
	Name  string
	Bytes []byte
}

var certBuiltinFontList = []certBuiltinFont{
	{ID: "sans", Name: "思源黑体（Noto Sans SC）", Bytes: certwmFontSans},
	{ID: "serif", Name: "思源宋体（Noto Serif SC）", Bytes: certwmFontSerif},
	{ID: "kai", Name: "霞鹜文楷（LXGW WenKai）", Bytes: certwmFontKai},
}

func certBuiltinFontByID(id string) (certBuiltinFont, bool) {
	for _, f := range certBuiltinFontList {
		if f.ID == id {
			return f, true
		}
	}
	return certBuiltinFont{}, false
}

var (
	builtinFontMu    sync.Mutex
	builtinFontCache = map[string]*opentype.Font{}
)

// watermarkFont returns the default built-in font (Noto Sans SC subset).
func watermarkFont() *opentype.Font {
	return builtinWatermarkFont("sans")
}

// builtinWatermarkFont returns a parsed built-in font by id (nil if unknown).
func builtinWatermarkFont(id string) *opentype.Font {
	id = strings.ToLower(strings.TrimSpace(id))
	if id == "" {
		id = "sans"
	}
	builtinFontMu.Lock()
	if f := builtinFontCache[id]; f != nil {
		builtinFontMu.Unlock()
		return f
	}
	builtinFontMu.Unlock()
	bf, ok := certBuiltinFontByID(id)
	if !ok {
		return nil
	}
	f, err := opentype.Parse(bf.Bytes)
	if err != nil {
		return nil
	}
	builtinFontMu.Lock()
	builtinFontCache[id] = f
	builtinFontMu.Unlock()
	return f
}

// applyCertStripes paints the subtle diagonal stripe pattern onto dst.
func applyCertStripes(dst *image.RGBA) {
	if dst == nil {
		return
	}
	b := dst.Bounds()
	w, h := b.Dx(), b.Dy()
	for y := 0; y < h; y++ {
		for x := 0; x < w; x++ {
			if (x+y)%72 >= 5 {
				continue
			}
			i := dst.PixOffset(x+b.Min.X, y+b.Min.Y)
			r, g, bl := dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2]
			const a = 0.12
			dst.Pix[i] = uint8(math.Round(float64(r)*(1-a) + 28*a))
			dst.Pix[i+1] = uint8(math.Round(float64(g)*(1-a) + 95*a))
			dst.Pix[i+2] = uint8(math.Round(float64(bl)*(1-a) + 168*a))
		}
	}
}

// bakeWatermarkText draws the tiled, rotated watermark text onto dst. Sizes
// and spacing are expressed in "card CSS px" (the page shows thumbnails about
// 220px wide) and scaled up to the preview image width so the baked text looks
// like the on-page watermark even though the preview is up to 1400px wide.
func bakeWatermarkText(dst *image.RGBA, text string, opacityPct, sizePx, angleDeg, gapPx int, f *opentype.Font) {
	if dst == nil || text == "" {
		return
	}
	if f == nil {
		f = watermarkFont()
	}
	if f == nil {
		return
	}
	b := dst.Bounds()
	W, H := b.Dx(), b.Dy()
	if W <= 0 || H <= 0 {
		return
	}
	// The watermark editor previews on a ~400px wide box, so scale sizes and
	// spacing relative to 400px to keep the baked look consistent with it.
	scale := float64(W) / 400.0
	if scale < 0.5 {
		scale = 0.5
	}
	fontPx := float64(sizePx) * scale
	if fontPx < 10 {
		fontPx = 10
	}
	if fontPx > 240 {
		fontPx = 240
	}
	gap := int(math.Round(float64(gapPx) * scale))
	if gap < 48 {
		gap = 48
	}
	if gap > W*2 {
		gap = W * 2
	}
	face, err := opentype.NewFace(f, &opentype.FaceOptions{Size: fontPx, DPI: 72, Hinting: font.HintingNone})
	if err != nil || face == nil {
		return
	}
	metrics := face.Metrics()
	ascent := metrics.Ascent.Ceil()
	descent := metrics.Descent.Ceil()
	adv := font.MeasureString(face, text).Ceil()
	tw := adv + 12
	th := ascent + descent + 12
	if tw < 2 || th < 2 {
		return
	}
	tmp := image.NewRGBA(image.Rect(0, 0, tw, th))
	col := color.NRGBA{R: 28, G: 95, B: 168, A: 255}
	d := &font.Drawer{Dst: tmp, Src: image.NewUniform(col), Face: face, Dot: fixed.P(6, 6+ascent)}
	d.DrawString(text)

	// Scale the whole premultiplied RGBA (not just alpha) by the configured
	// opacity so the composited text keeps the intended colour; scaling only
	// the alpha channel would force RGB toward white and wash the text out.
	op := float32(opacityPct) / 100.0
	if op < 0.05 {
		op = 0.05
	} else if op > 0.8 {
		op = 0.8
	}
	for i := 0; i < len(tmp.Pix); i++ {
		tmp.Pix[i] = uint8(float32(tmp.Pix[i]) * op)
	}

	// Rotate the text into a tile that fully contains its rotated bounding
	// box (never clipping the string), then stamp it on a centered grid whose
	// pitch is at least the configured gap. When the leftover space is large
	// enough for one more row/column without touching the text, add it.
	theta := float64(angleDeg) * math.Pi / 180
	cosA, sinA := math.Cos(theta), math.Sin(theta)
	rotW := math.Abs(float64(tw)*cosA) + math.Abs(float64(th)*sinA)
	rotH := math.Abs(float64(tw)*sinA) + math.Abs(float64(th)*cosA)
	cellW := int(math.Ceil(rotW)) + 8
	cellH := int(math.Ceil(rotH)) + 8
	if cellW > W {
		cellW = W
	}
	if cellH > H {
		cellH = H
	}
	cell := image.NewRGBA(image.Rect(0, 0, cellW, cellH))
	ccx, ccy := float64(cellW)/2, float64(cellH)/2
	scx, scy := float64(tw)/2, float64(th)/2
	m := f64.Aff3{
		cosA, -sinA, ccx - cosA*scx + sinA*scy,
		sinA, cosA, ccy - sinA*scx - cosA*scy,
	}
	gdraw.BiLinear.Transform(cell, m, tmp, tmp.Bounds(), gdraw.Over, nil)

	pitchX, pitchY := gap, gap
	if cellW+4 > pitchX {
		pitchX = cellW + 4
	}
	if cellH+4 > pitchY {
		pitchY = cellH + 4
	}
	fitCount := func(dim, pitch, cell int) int {
		n := dim / pitch
		if n < 1 {
			n = 1
		}
		nextTotal := (n + 1) * pitch
		if nextTotal > dim {
			overflow := (nextTotal - dim) / 2
			if overflow <= (pitch-cell)/2 {
				n++
			}
		}
		return n
	}
	cols := fitCount(W, pitchX, cellW)
	rows := fitCount(H, pitchY, cellH)
	offX := (W - cols*pitchX) / 2
	offY := (H - rows*pitchY) / 2
	for ry := 0; ry < rows; ry++ {
		for cx := 0; cx < cols; cx++ {
			x := offX + cx*pitchX + (pitchX-cellW)/2
			y := offY + ry*pitchY + (pitchY-cellH)/2
			r := image.Rect(x, y, x+cellW, y+cellH).Add(b.Min)
			gdraw.Draw(dst, r.Intersect(b), cell, image.Point{}, gdraw.Over)
		}
	}
}

// certResizeRGBA scales img so its longest side is at most maxDim (aspect
// ratio preserved), flattening transparent pixels onto white. No watermark is
// applied here: the result is the clean base that previews are baked from.
func certResizeRGBA(img image.Image, maxDim int) *image.RGBA {
	b := img.Bounds()
	w, h := b.Dx(), b.Dy()
	if w <= 0 || h <= 0 {
		return image.NewRGBA(image.Rect(0, 0, 1, 1))
	}
	scale := 1.0
	if w > maxDim || h > maxDim {
		scale = math.Min(float64(maxDim)/float64(w), float64(maxDim)/float64(h))
	}
	dw := int(math.Round(float64(w) * scale))
	dh := int(math.Round(float64(h) * scale))
	if dw < 1 {
		dw = 1
	}
	if dh < 1 {
		dh = 1
	}
	dst := image.NewRGBA(image.Rect(0, 0, dw, dh))
	sample := func(x, y int, out *color.NRGBA) {
		if x < 0 {
			x = 0
		} else if x >= w {
			x = w - 1
		}
		if y < 0 {
			y = 0
		} else if y >= h {
			y = h - 1
		}
		*out = color.NRGBAModel.Convert(img.At(b.Min.X+x, b.Min.Y+y)).(color.NRGBA)
	}
	var c00, c10, c01, c11 color.NRGBA
	for y := 0; y < dh; y++ {
		sy := (float64(y)+0.5)*float64(h)/float64(dh) - 0.5
		iy := int(math.Floor(sy))
		fy := sy - float64(iy)
		if iy < 0 {
			iy = 0
			fy = 0
		}
		if iy >= h-1 {
			iy = h - 1
			fy = 0
		}
		for x := 0; x < dw; x++ {
			sx := (float64(x)+0.5)*float64(w)/float64(dw) - 0.5
			ix := int(math.Floor(sx))
			fx := sx - float64(ix)
			if ix < 0 {
				ix = 0
				fx = 0
			}
			if ix >= w-1 {
				ix = w - 1
				fx = 0
			}
			if fy == 0 {
				sample(ix, iy, &c00)
				sample(ix+1, iy, &c10)
				c01, c11 = c00, c10
			} else if fx == 0 {
				sample(ix, iy, &c00)
				sample(ix, iy+1, &c01)
				c10, c11 = c00, c01
			} else {
				sample(ix, iy, &c00)
				sample(ix+1, iy, &c10)
				sample(ix, iy+1, &c01)
				sample(ix+1, iy+1, &c11)
			}
			blend := func(a, bb, c, d uint8) uint8 {
				top := float64(a)*(1-fx) + float64(bb)*fx
				bot := float64(c)*(1-fx) + float64(d)*fx
				v := top*(1-fy) + bot*fy
				if v < 0 {
					v = 0
				} else if v > 255 {
					v = 255
				}
				return uint8(math.Round(v))
			}
			alpha := blend(c00.A, c10.A, c01.A, c11.A)
			comp := func(ch uint8) uint8 {
				a := float64(alpha) / 255.0
				return uint8(math.Round(float64(ch)*a + 255*(1-a)))
			}
			r := comp(blend(c00.R, c10.R, c01.R, c11.R))
			g := comp(blend(c00.G, c10.G, c01.G, c11.G))
			bl := comp(blend(c00.B, c10.B, c01.B, c11.B))
			i := dst.PixOffset(x, y)
			dst.Pix[i], dst.Pix[i+1], dst.Pix[i+2], dst.Pix[i+3] = r, g, bl, 255
		}
	}
	return dst
}

// writeCertBaseFile writes the clean (watermark-free) resized base JPEG.
func writeCertBaseFile(dstPath string, img image.Image) error {
	if err := os.MkdirAll(filepath.Dir(dstPath), 0o700); err != nil {
		return err
	}
	base := certResizeRGBA(img, certPreviewMaxDim)
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, base, &jpeg.Options{Quality: 85}); err != nil {
		return err
	}
	return writeFileAtomic(dstPath, buf.Bytes(), 0o600)
}

// writeCertBaseFromFile decodes srcPath and stores it as a clean base JPEG.
func writeCertBaseFromFile(srcPath, dstPath string) error {
	f, err := os.Open(srcPath)
	if err != nil {
		return err
	}
	img, _, derr := image.Decode(f)
	_ = f.Close()
	if derr != nil {
		return derr
	}
	return writeCertBaseFile(dstPath, img)
}

// bakeCertPreviewFromBase renders the public preview JPEG (stripes + tiled
// watermark text) from a clean base image. skipStripes lets callers avoid
// double-striping when adopting a legacy preview that already had stripes.
func bakeCertPreviewFromBase(basePath, previewPath string, wm CertWatermark, text string, skipStripes bool, wmFont *opentype.Font) error {
	f, err := os.Open(basePath)
	if err != nil {
		return err
	}
	img, _, derr := image.Decode(f)
	_ = f.Close()
	if derr != nil {
		return derr
	}
	rgba, ok := img.(*image.RGBA)
	if !ok {
		b := img.Bounds()
		rgba = image.NewRGBA(image.Rect(0, 0, b.Dx(), b.Dy()))
		gdraw.Draw(rgba, rgba.Bounds(), img, b.Min, gdraw.Src)
	}
	if wm.Enabled {
		showStripes := wm.ShowStripes == nil || *wm.ShowStripes
		if showStripes && !skipStripes {
			applyCertStripes(rgba)
		}
		if text != "" {
			bakeWatermarkText(rgba, text, wm.Opacity, wm.Size, wm.Angle, wm.Gap, wmFont)
		}
	}
	if err := os.MkdirAll(filepath.Dir(previewPath), 0o700); err != nil {
		return err
	}
	var buf bytes.Buffer
	if err := jpeg.Encode(&buf, rgba, &jpeg.Options{Quality: 80}); err != nil {
		return err
	}
	return writeFileAtomic(previewPath, buf.Bytes(), 0o600)
}
