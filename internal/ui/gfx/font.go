package gfx

import (
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"os"
	"strings"
	"sync"
	"unicode"

	"golang.org/x/image/font"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/font/sfnt"
	"golang.org/x/image/math/fixed"

	"ma-rocknix/internal/logging"
	"ma-rocknix/internal/ui/assets"
)

type faceKind int

const (
	faceRegular faceKind = iota
	faceBold
	faceThai
	faceCJK
)

type faceKey struct {
	sizeTenths int
	kind       faceKind
}

type FontBank struct {
	regular   *opentype.Font
	bold      *opentype.Font
	thai      *opentype.Font
	cjk       *opentype.Font
	cjkLoaded bool

	mu      sync.Mutex
	faces   map[faceKey]font.Face
	sfntBuf sfnt.Buffer
}

var cjkFallbackPaths = []string{
	"/storage/.config/emulationstation/resources/DroidSansFallbackFull.ttf",
	"/usr/share/fonts/truetype/droid/DroidSansFallbackFull.ttf",
	"/usr/share/fonts/truetype/noto-cjk/NotoSansCJKsc-Regular.otf",
	"/usr/share/fonts/opentype/noto/NotoSansCJK-Regular.ttc",
	"/usr/share/fonts/truetype/wqy/wqy-microhei.ttc",
}

func LoadEmbeddedFonts() (*FontBank, error) {
	regData, err := assets.Fonts.ReadFile("fonts/NotoSans-Regular.ttf")
	if err != nil {
		return nil, fmt.Errorf("read regular font: %w", err)
	}
	boldData, err := assets.Fonts.ReadFile("fonts/NotoSans-Bold.ttf")
	if err != nil {
		return nil, fmt.Errorf("read bold font: %w", err)
	}
	thaiData, err := assets.Fonts.ReadFile("fonts/NotoSansThai-Regular.ttf")
	if err != nil {
		return nil, fmt.Errorf("read thai font: %w", err)
	}
	reg, err := opentype.Parse(regData)
	if err != nil {
		return nil, err
	}
	bold, err := opentype.Parse(boldData)
	if err != nil {
		return nil, err
	}
	thai, err := opentype.Parse(thaiData)
	if err != nil {
		return nil, err
	}
	return &FontBank{regular: reg, bold: bold, thai: thai, faces: map[faceKey]font.Face{}}, nil
}

func isThaiRune(r rune) bool { return unicode.In(r, unicode.Thai) }

func isThaiCombiningMark(r rune) bool {
	return r == 0x0E31 || (r >= 0x0E34 && r <= 0x0E3A) || (r >= 0x0E47 && r <= 0x0E4E)
}

func isThaiUpperVowel(r rune) bool {
	return r == 0x0E31 || (r >= 0x0E34 && r <= 0x0E37) || r == 0x0E47 || r == 0x0E4D
}

func isThaiToneMark(r rune) bool {
	return (r >= 0x0E48 && r <= 0x0E4B) || r == 0x0E4C
}

func isCJKRune(r rune) bool {
	return unicode.In(r, unicode.Han, unicode.Hiragana, unicode.Katakana, unicode.Hangul) ||
		(r >= 0x3000 && r <= 0x303F) ||
		(r >= 0xFF00 && r <= 0xFFEF)
}

func (fb *FontBank) ensureCJKLoadedLocked() *opentype.Font {
	if fb.cjkLoaded {
		return fb.cjk
	}
	fb.cjkLoaded = true
	for _, p := range cjkFallbackPaths {
		data, err := os.ReadFile(p)
		if err != nil {
			continue
		}
		f, err := opentype.Parse(data)
		if err != nil {
			logging.Debug("UI", "skip fallback font %s: %v", p, err)
			continue
		}
		fb.cjk = f
		logging.Info("UI", "loaded CJK fallback font: %s (%d bytes)", p, len(data))
		return fb.cjk
	}
	logging.Warn("UI", "no system CJK fallback font found")
	return nil
}

func (fb *FontBank) hasGlyphLocked(f *opentype.Font, r rune) bool {
	if f == nil {
		return false
	}
	idx, err := f.GlyphIndex(&fb.sfntBuf, r)
	return err == nil && idx != 0
}

func (fb *FontBank) selectFaceLocked(r rune, size float64, bold bool) (font.Face, faceKind) {
	if isThaiRune(r) {
		return fb.getFaceKindLocked(size, faceThai), faceThai
	}
	primaryKind := faceRegular
	primaryFont := fb.regular
	if bold {
		primaryKind = faceBold
		primaryFont = fb.bold
	}
	if !isCJKRune(r) && fb.hasGlyphLocked(primaryFont, r) {
		return fb.getFaceKindLocked(size, primaryKind), primaryKind
	}
	if cjk := fb.ensureCJKLoadedLocked(); cjk != nil && fb.hasGlyphLocked(cjk, r) {
		return fb.getFaceKindLocked(size, faceCJK), faceCJK
	}
	return fb.getFaceKindLocked(size, primaryKind), primaryKind
}

func (fb *FontBank) getFaceKindLocked(size float64, kind faceKind) font.Face {
	key := faceKey{sizeTenths: int(size * 10), kind: kind}
	if f, ok := fb.faces[key]; ok {
		return f
	}
	src := fb.regular
	switch kind {
	case faceBold:
		src = fb.bold
	case faceThai:
		src = fb.thai
	case faceCJK:
		src = fb.cjk
	}
	if src == nil {
		return nil
	}
	f, err := opentype.NewFace(src, &opentype.FaceOptions{Size: size, DPI: 72, Hinting: font.HintingFull})
	if err != nil {
		return nil
	}
	fb.faces[key] = f
	return f
}

func (fb *FontBank) DrawText(dst *image.RGBA, x, y int, text string, size float64, bold bool, col color.RGBA) int {
	if text == "" {
		return 0
	}
	fb.mu.Lock()
	defer fb.mu.Unlock()
	dot := fixed.Point26_6{X: fixed.I(x), Y: fixed.I(y)}
	src := &image.Uniform{C: col}
	var prevFace font.Face
	var prevRune rune = -1
	prevUpperVowel := false
	for _, r := range text {
		face, _ := fb.selectFaceLocked(r, size, bold)
		if face == nil {
			continue
		}
		if prevFace == face && prevRune >= 0 && !isThaiCombiningMark(r) {
			dot.X += face.Kern(prevRune, r)
		}
		drawDot := dot
		if isThaiCombiningMark(r) {
			if prevUpperVowel && isThaiToneMark(r) {
				drawDot.Y -= fixed.I(max(2, int(size*0.22)))
			}
			dr, mask, maskp, _, ok := face.Glyph(drawDot, r)
			if ok {
				draw.DrawMask(dst, dr, src, image.Point{}, mask, maskp, draw.Over)
			}
			if isThaiUpperVowel(r) {
				prevUpperVowel = true
			}
			prevFace = face
			prevRune = r
			continue
		}
		dr, mask, maskp, adv, ok := face.Glyph(drawDot, r)
		if ok {
			draw.DrawMask(dst, dr, src, image.Point{}, mask, maskp, draw.Over)
			dot.X += adv
		}
		prevUpperVowel = false
		prevFace = face
		prevRune = r
	}
	return dot.X.Round() - x
}

func (fb *FontBank) MeasureWidth(text string, size float64, bold bool) int {
	fb.mu.Lock()
	defer fb.mu.Unlock()
	var total fixed.Int26_6
	for _, r := range text {
		if isThaiCombiningMark(r) {
			continue
		}
		face, _ := fb.selectFaceLocked(r, size, bold)
		if face == nil {
			continue
		}
		if adv, ok := face.GlyphAdvance(r); ok {
			total += adv
		}
	}
	return total.Round()
}

func (fb *FontBank) Truncate(text string, size float64, bold bool, maxWidth int) string {
	if maxWidth <= 0 || fb.MeasureWidth(text, size, bold) <= maxWidth {
		return text
	}
	runes := []rune(text)
	for len(runes) > 0 {
		cand := string(runes) + "..."
		if fb.MeasureWidth(cand, size, bold) <= maxWidth {
			return cand
		}
		runes = runes[:len(runes)-1]
	}
	return "..."
}

func (fb *FontBank) Wrap(text string, size float64, bold bool, maxWidth, maxLines int) []string {
	if maxWidth <= 0 || maxLines <= 0 {
		return nil
	}
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	cur := words[0]
	for _, w := range words[1:] {
		cand := cur + " " + w
		if fb.MeasureWidth(cand, size, bold) <= maxWidth {
			cur = cand
		} else {
			lines = append(lines, cur)
			cur = w
		}
		if len(lines) >= maxLines {
			break
		}
	}
	if len(lines) < maxLines && cur != "" {
		lines = append(lines, fb.Truncate(cur, size, bold, maxWidth))
	}
	return lines
}
