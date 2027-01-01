package gfx

import (
	"image"
	"image/color"
	"image/draw"
	_ "image/jpeg"
	_ "image/png"
	"os"

	xdraw "golang.org/x/image/draw"
	_ "golang.org/x/image/webp"
)

type Canvas struct {
	Img   *image.RGBA
	W, H  int
	Fonts *FontBank
}

func NewCanvas(w, h int, fonts *FontBank) *Canvas {
	return &Canvas{
		Img:   image.NewRGBA(image.Rect(0, 0, w, h)),
		W:     w,
		H:     h,
		Fonts: fonts,
	}
}

func (c *Canvas) Clear(col color.RGBA) {
	draw.Draw(c.Img, c.Img.Bounds(), &image.Uniform{C: col}, image.Point{}, draw.Src)
}

func (c *Canvas) FillRect(x, y, w, h int, col color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	r := image.Rect(x, y, x+w, y+h).Intersect(c.Img.Bounds())
	if r.Empty() {
		return
	}
	if col.A == 255 {
		draw.Draw(c.Img, r, &image.Uniform{C: col}, image.Point{}, draw.Src)
	} else {
		draw.Draw(c.Img, r, &image.Uniform{C: col}, image.Point{}, draw.Over)
	}
}

func (c *Canvas) StrokeRect(x, y, w, h, thickness int, col color.RGBA) {
	if thickness <= 0 {
		thickness = 1
	}
	c.FillRect(x, y, w, thickness, col)
	c.FillRect(x, y+h-thickness, w, thickness, col)
	c.FillRect(x, y, thickness, h, col)
	c.FillRect(x+w-thickness, y, thickness, h, col)
}

func (c *Canvas) FillCircle(cx, cy, r int, col color.RGBA) {
	if r <= 0 {
		return
	}
	r2 := r * r
	for dy := -r; dy <= r; dy++ {
		for dx := -r; dx <= r; dx++ {
			if dx*dx+dy*dy <= r2 {
				c.blendPixel(cx+dx, cy+dy, col)
			}
		}
	}
}

func (c *Canvas) FillRoundRect(x, y, w, h, rad int, col color.RGBA) {
	if rad <= 0 {
		c.FillRect(x, y, w, h, col)
		return
	}
	if rad*2 > w {
		rad = w / 2
	}
	if rad*2 > h {
		rad = h / 2
	}
	c.FillRect(x+rad, y, w-2*rad, h, col)
	c.FillRect(x, y+rad, rad, h-2*rad, col)
	c.FillRect(x+w-rad, y+rad, rad, h-2*rad, col)
	r2 := rad * rad
	for dy := 0; dy < rad; dy++ {
		for dx := 0; dx < rad; dx++ {
			ox := rad - 1 - dx
			oy := rad - 1 - dy
			if ox*ox+oy*oy <= r2 {
				c.blendPixel(x+dx, y+dy, col)
				c.blendPixel(x+w-1-dx, y+dy, col)
				c.blendPixel(x+dx, y+h-1-dy, col)
				c.blendPixel(x+w-1-dx, y+h-1-dy, col)
			}
		}
	}
}

func (c *Canvas) StrokeRoundRect(x, y, w, h, rad int, col color.RGBA) {
	c.StrokeRect(x, y, w, h, 2, col)
}

func (c *Canvas) blendPixel(x, y int, col color.RGBA) {
	if x < 0 || y < 0 || x >= c.W || y >= c.H {
		return
	}
	off := c.Img.PixOffset(x, y)
	if col.A == 255 {
		c.Img.Pix[off] = col.R
		c.Img.Pix[off+1] = col.G
		c.Img.Pix[off+2] = col.B
		c.Img.Pix[off+3] = 255
		return
	}
	a := uint32(col.A)
	inv := 255 - a
	c.Img.Pix[off] = uint8((uint32(col.R)*a + uint32(c.Img.Pix[off])*inv) / 255)
	c.Img.Pix[off+1] = uint8((uint32(col.G)*a + uint32(c.Img.Pix[off+1])*inv) / 255)
	c.Img.Pix[off+2] = uint8((uint32(col.B)*a + uint32(c.Img.Pix[off+2])*inv) / 255)
	c.Img.Pix[off+3] = 255
}

func (c *Canvas) DrawProgressBar(x, y, w, h int, frac float64, track, fill color.RGBA) {
	if frac < 0 {
		frac = 0
	}
	if frac > 1 {
		frac = 1
	}
	rad := h / 2
	c.FillRoundRect(x, y, w, h, rad, track)
	fw := int(float64(w) * frac)
	if fw > 0 {
		c.FillRoundRect(x, y, fw, h, rad, fill)
	}
}

func (c *Canvas) DrawPill(x, y int, text string, bg, fg color.RGBA, size float64) int {
	if c.Fonts == nil {
		return 0
	}
	tw := c.Fonts.MeasureWidth(text, size, true)
	pw := tw + 14
	ph := int(size) + 8
	c.FillRoundRect(x, y, pw, ph, ph/2, bg)
	c.Fonts.DrawText(c.Img, x+7, y+ph/2+int(size*0.35), text, size, true, fg)
	return pw
}

func (c *Canvas) DrawText(x, y int, text string, size float64, bold bool, col color.RGBA) {
	if c.Fonts == nil {
		return
	}
	c.Fonts.DrawText(c.Img, x, y, text, size, bold, col)
}

func (c *Canvas) DrawTextClipped(x, y, maxWidth int, text string, size float64, bold bool, col color.RGBA) {
	if c.Fonts == nil {
		return
	}
	clipped := c.Fonts.Truncate(text, size, bold, maxWidth)
	c.Fonts.DrawText(c.Img, x, y, clipped, size, bold, col)
}

func (c *Canvas) DrawWrappedText(x, y, maxWidth, maxLines int, text string, size float64, bold bool, col color.RGBA) {
	if c.Fonts == nil || text == "" {
		return
	}
	lines := c.Fonts.Wrap(text, size, bold, maxWidth, maxLines)
	lineH := int(size * 1.35)
	for i, line := range lines {
		c.Fonts.DrawText(c.Img, x, y+i*lineH, line, size, bold, col)
	}
}

func (c *Canvas) BlitImageFit(src image.Image, x, y, w, h int) {
	if src == nil || w <= 0 || h <= 0 {
		return
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	scale := float64(w) / float64(sw)
	if s2 := float64(h) / float64(sh); s2 < scale {
		scale = s2
	}
	dw := max(1, int(float64(sw)*scale))
	dh := max(1, int(float64(sh)*scale))
	dx := x + (w-dw)/2
	dy := y + (h-dh)/2
	dst := image.Rect(dx, dy, dx+dw, dy+dh).Intersect(c.Img.Bounds())
	if dst.Empty() {
		return
	}
	xdraw.BiLinear.Scale(c.Img, image.Rect(dx, dy, dx+dw, dy+dh), src, sb, draw.Over, nil)
}

// BlitImageCover scales and center-crops src to fill (x, y, w, h) with no black bars.
func (c *Canvas) BlitImageCover(src image.Image, x, y, w, h int) {
	if src == nil || w <= 0 || h <= 0 {
		return
	}
	sb := src.Bounds()
	sw, sh := sb.Dx(), sb.Dy()
	if sw <= 0 || sh <= 0 {
		return
	}
	srcAspect := float64(sw) / float64(sh)
	dstAspect := float64(w) / float64(h)
	crop := sb
	if srcAspect > dstAspect {
		cw := max(1, int(float64(sh)*dstAspect))
		ox := (sw - cw) / 2
		crop = image.Rect(sb.Min.X+ox, sb.Min.Y, sb.Min.X+ox+cw, sb.Max.Y)
	} else if srcAspect < dstAspect {
		ch := max(1, int(float64(sw)/dstAspect))
		oy := (sh - ch) / 2
		crop = image.Rect(sb.Min.X, sb.Min.Y+oy, sb.Max.X, sb.Min.Y+oy+ch)
	}
	dst := image.Rect(x, y, x+w, y+h)
	if dst.Intersect(c.Img.Bounds()).Empty() {
		return
	}
	xdraw.BiLinear.Scale(c.Img, dst, src, crop, draw.Over, nil)
}

// FillVerticalGradient draws a vertical RGBA gradient blended over the canvas.
func (c *Canvas) FillVerticalGradient(x, y, w, h int, top, bottom color.RGBA) {
	if w <= 0 || h <= 0 {
		return
	}
	lerp := func(a, b uint8, t float64) uint8 {
		return uint8(float64(a)*(1-t) + float64(b)*t + 0.5)
	}
	denom := float64(max(1, h-1))
	for row := 0; row < h; row++ {
		t := float64(row) / denom
		col := color.RGBA{
			R: lerp(top.R, bottom.R, t),
			G: lerp(top.G, bottom.G, t),
			B: lerp(top.B, bottom.B, t),
			A: lerp(top.A, bottom.A, t),
		}
		if col.A == 0 {
			continue
		}
		c.FillRect(x, y+row, w, 1, col)
	}
}

func LoadImage(path string) (image.Image, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	img, _, err := image.Decode(f)
	return img, err
}
