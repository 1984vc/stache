package ogcard

import (
	"bytes"
	"image"
	"image/color"
	"image/png"
	"math"
	"strings"

	"golang.org/x/image/font"
	"golang.org/x/image/font/gofont/gobold"
	"golang.org/x/image/font/gofont/goregular"
	"golang.org/x/image/font/opentype"
	"golang.org/x/image/math/fixed"
)

const (
	Width  = 1200
	Height = 630
)

// Card is the content rendered into a 1200x630 link preview image.
type Card struct {
	Title       string
	Description string
	Footer      string
	Kind        string
}

var (
	boldFont    = mustParseFont(gobold.TTF)
	regularFont = mustParseFont(goregular.TTF)
)

func mustParseFont(data []byte) *opentype.Font {
	f, err := opentype.Parse(data)
	if err != nil {
		panic(err)
	}
	return f
}

func face(f *opentype.Font, size float64) font.Face {
	fc, err := opentype.NewFace(f, &opentype.FaceOptions{
		Size:    size,
		DPI:     72,
		Hinting: font.HintingNone,
	})
	if err != nil {
		panic(err)
	}
	return fc
}

// Render draws a branded 1200x630 PNG preview card.
func Render(c Card) ([]byte, error) {
	img := image.NewRGBA(image.Rect(0, 0, Width, Height))
	drawBackground(img)
	drawPanel(img)

	titleFace := face(boldFont, 62)
	defer titleFace.Close()
	descFace := face(regularFont, 30)
	defer descFace.Close()
	metaFace := face(regularFont, 23)
	defer metaFace.Close()
	brandFace := face(boldFont, 30)
	defer brandFace.Close()
	pillFace := face(boldFont, 20)
	defer pillFace.Close()

	// Brand mark + wordmark.
	drawRoundedRect(img, 84, 66, 128, 110, 13, color.NRGBA{124, 123, 247, 255})
	drawCircle(img, 106, 88, 7, color.NRGBA{255, 255, 255, 235})
	drawText(img, brandFace, 144, 101, "stache", color.NRGBA{236, 236, 242, 255})

	// Kind pill in the top right.
	kind := strings.ToUpper(strings.TrimSpace(c.Kind))
	if kind != "" {
		pw := measure(pillFace, kind)
		pillW := pw + 34
		drawRoundedRect(img, 1116-pillW, 72, 1116, 110, 19, color.NRGBA{124, 123, 247, 38})
		drawText(img, pillFace, 1116-pillW+17, 98, kind, color.NRGBA{175, 174, 255, 255})
	}

	// Title, up to 3 lines.
	title := strings.TrimSpace(c.Title)
	if title == "" {
		title = "Shared on stache"
	}
	titleLines := wrapText(titleFace, title, 1032, 3)
	y := 232
	for _, line := range titleLines {
		drawText(img, titleFace, 84, y, line, color.NRGBA{236, 236, 242, 255})
		y += 76
	}

	// Description, up to 2 lines.
	desc := strings.TrimSpace(c.Description)
	if desc != "" {
		descY := y - 12
		for i, line := range wrapText(descFace, desc, 1032, 2) {
			drawText(img, descFace, 84, descY+i*42, line, color.NRGBA{154, 154, 168, 255})
		}
	}

	// Footer line + path/bucket.
	drawRect(img, 84, 520, 1116, 521, color.NRGBA{255, 255, 255, 22})
	footer := strings.TrimSpace(c.Footer)
	if footer != "" {
		footer = truncateText(metaFace, footer, 1032)
		drawText(img, metaFace, 84, 568, footer, color.NRGBA{143, 144, 162, 255})
	}

	var out bytes.Buffer
	enc := png.Encoder{CompressionLevel: png.BestSpeed}
	if err := enc.Encode(&out, img); err != nil {
		return nil, err
	}
	return out.Bytes(), nil
}

func drawBackground(img *image.RGBA) {
	for y := 0; y < Height; y++ {
		for x := 0; x < Width; x++ {
			t := float64(x)/float64(Width-1)*0.65 + float64(y)/float64(Height-1)*0.35
			// Deep indigo/charcoal gradient.
			r := uint8(9 + t*13)
			g := uint8(9 + t*9)
			b := uint8(15 + t*32)
			// Soft glow near the top right.
			dx := float64(x - 980)
			dy := float64(y - 70)
			d := math.Sqrt(dx*dx+dy*dy) / 520
			if d < 1 {
				alpha := (1 - d) * (1 - d) * 0.42
				r = uint8(float64(r)*(1-alpha) + 124*alpha)
				g = uint8(float64(g)*(1-alpha) + 123*alpha)
				b = uint8(float64(b)*(1-alpha) + 247*alpha)
			}
			// Subtle glow bottom left.
			dx2 := float64(x - 80)
			dy2 := float64(y - 640)
			d2 := math.Sqrt(dx2*dx2+dy2*dy2) / 480
			if d2 < 1 {
				alpha := (1 - d2) * (1 - d2) * 0.16
				r = uint8(float64(r)*(1-alpha) + 124*alpha)
				g = uint8(float64(g)*(1-alpha) + 123*alpha)
				b = uint8(float64(b)*(1-alpha) + 247*alpha)
			}
			img.SetRGBA(x, y, color.RGBA{R: r, G: g, B: b, A: 255})
		}
	}
}

func drawPanel(img *image.RGBA) {
	// Faint inset frame for depth.
	drawRoundedOutline(img, 22, 22, Width-22, Height-22, 30, color.NRGBA{255, 255, 255, 24})
	drawRoundedOutline(img, 23, 23, Width-23, Height-23, 29, color.NRGBA{0, 0, 0, 70})
}

func measure(f font.Face, s string) int {
	return int(math.Ceil(float64(font.MeasureString(f, s)) / 64.0))
}

func truncateText(f font.Face, s string, maxWidth int) string {
	if measure(f, s) <= maxWidth {
		return s
	}
	runes := []rune(s)
	for len(runes) > 0 && measure(f, string(runes)+"…") > maxWidth {
		runes = runes[:len(runes)-1]
	}
	return strings.TrimSpace(string(runes)) + "…"
}

func wrapText(f font.Face, text string, maxWidth, maxLines int) []string {
	words := strings.Fields(text)
	if len(words) == 0 {
		return nil
	}
	var lines []string
	var cur string
	flush := func() bool {
		if cur == "" {
			return false
		}
		lines = append(lines, cur)
		cur = ""
		return len(lines) == maxLines
	}
	for _, word := range words {
		for measure(f, word) > maxWidth {
			// Break very long unbroken text by rune.
			runes := []rune(word)
			cut := len(runes)
			for cut > 1 && measure(f, string(runes[:cut])) > maxWidth {
				cut--
			}
			if cur != "" {
				if measure(f, cur+" "+string(runes[:cut])) <= maxWidth {
					cur += " " + string(runes[:cut])
					if flush() {
						break
					}
				} else {
					flush()
					cur = string(runes[:cut])
				}
			} else {
				cur = string(runes[:cut])
			}
			word = string(runes[cut:])
			if word == "" {
				break
			}
		}
		if len(lines) == maxLines {
			break
		}
		if word == "" {
			continue
		}
		candidate := word
		if cur != "" {
			candidate = cur + " " + word
		}
		if measure(f, candidate) <= maxWidth {
			cur = candidate
		} else {
			if flush() {
				cur = ""
				break
			}
			cur = word
		}
	}
	if len(lines) < maxLines && cur != "" {
		lines = append(lines, cur)
	}
	// If text remains beyond the line budget, ellipsize the last line.
	renderedWords := len(strings.Fields(strings.Join(lines, " ")))
	if renderedWords < len(words) && len(lines) > 0 {
		last := lines[len(lines)-1]
		// Reserve room for the ellipsis and as much of the remaining text as fits.
		rest := strings.Join(words[renderedWords:], " ")
		combined := last + " " + rest
		lines[len(lines)-1] = truncateText(f, combined, maxWidth)
	}
	return lines
}

func drawText(img *image.RGBA, f font.Face, x, baseline int, s string, c color.NRGBA) {
	d := font.Drawer{
		Dst:  img,
		Src:  image.NewUniform(c),
		Face: f,
		Dot:  fixed.P(x, baseline),
	}
	d.DrawString(s)
}

func blendPixel(img *image.RGBA, x, y int, c color.NRGBA) {
	if x < 0 || y < 0 || x >= Width || y >= Height || c.A == 0 {
		return
	}
	idx := y*img.Stride + x*4
	sa := float64(c.A) / 255.0
	da := float64(img.Pix[idx+3]) / 255.0
	outA := sa + da*(1-sa)
	if outA <= 0 {
		return
	}
	for i, sc := range []uint8{c.R, c.G, c.B} {
		dc := float64(img.Pix[idx+i])
		out := (float64(sc)*sa + dc*da*(1-sa)) / outA
		img.Pix[idx+i] = uint8(math.Round(out))
	}
	img.Pix[idx+3] = uint8(math.Round(outA * 255))
}

func drawRect(img *image.RGBA, x0, y0, x1, y1 int, c color.NRGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			blendPixel(img, x, y, c)
		}
	}
}

func drawCircle(img *image.RGBA, cx, cy, r int, c color.NRGBA) {
	for y := cy - r; y <= cy+r; y++ {
		for x := cx - r; x <= cx+r; x++ {
			dx := x - cx
			dy := y - cy
			if dx*dx+dy*dy <= r*r {
				blendPixel(img, x, y, c)
			}
		}
	}
}

func roundedContains(x, y, x0, y0, x1, y1, r int) bool {
	if x < x0 || x >= x1 || y < y0 || y >= y1 {
		return false
	}
	cx := 0
	if x < x0+r {
		cx = x0 + r
	} else if x >= x1-r {
		cx = x1 - r - 1
	}
	cy := 0
	if y < y0+r {
		cy = y0 + r
	} else if y >= y1-r {
		cy = y1 - r - 1
	}
	if cx == 0 || cy == 0 {
		return true
	}
	dx := x - cx
	dy := y - cy
	return dx*dx+dy*dy <= r*r
}

func drawRoundedRect(img *image.RGBA, x0, y0, x1, y1, r int, c color.NRGBA) {
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if roundedContains(x, y, x0, y0, x1, y1, r) {
				blendPixel(img, x, y, c)
			}
		}
	}
}

func drawRoundedOutline(img *image.RGBA, x0, y0, x1, y1, r int, c color.NRGBA) {
	outer := func(x, y int) bool { return roundedContains(x, y, x0, y0, x1, y1, r) }
	inner := func(x, y int) bool { return roundedContains(x, y, x0+1, y0+1, x1-1, y1-1, r-1) }
	for y := y0; y < y1; y++ {
		for x := x0; x < x1; x++ {
			if outer(x, y) && !inner(x, y) {
				blendPixel(img, x, y, c)
			}
		}
	}
}
