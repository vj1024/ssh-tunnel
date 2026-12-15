// Command genicons draws the application icon and writes every size the
// platforms need: the tray and executable on Windows, the launcher on
// Android. Run it from the repository root after changing the drawing:
//
//	go run ./cmd/genicons
package main

import (
	"bytes"
	"encoding/binary"
	"flag"
	"fmt"
	"image"
	"image/color"
	"image/png"
	"math"
	"os"
	"path/filepath"
)

func main() {
	root := flag.String("root", ".", "repository `root` to write into")
	flag.Parse()

	// The icon directory also stores the exe resources.
	sizes := []int{16, 32, 48, 256}
	pngs := map[int][]byte{}
	for _, s := range sizes {
		pngs[s] = encodePNG(render(s))
	}
	assetsDir := filepath.Join(*root, "internal", "assets")
	write(filepath.Join(assetsDir, "icon.ico"), buildICO(sizes, pngs))
	write(filepath.Join(assetsDir, "icon-256.png"), pngs[256])

	// The executable's icon group (cmd/windows/winres/winres.json) lists PNGs.
	for _, s := range sizes {
		write(filepath.Join(*root, "cmd", "windows", "winres", fmt.Sprintf("icon-%d.png", s)), pngs[s])
	}

	for density, size := range map[string]int{"mdpi": 48, "hdpi": 72, "xhdpi": 96, "xxhdpi": 144, "xxxhdpi": 192} {
		name := filepath.Join(*root, "android", "app", "src", "main", "res", "mipmap-"+density, "ic_launcher.png")
		write(name, encodePNG(render(size)))
	}
}

func write(name string, data []byte) {
	if err := os.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		panic(err)
	}
	if err := os.WriteFile(name, data, 0o644); err != nil {
		panic(err)
	}
}

func encodePNG(img image.Image) []byte {
	var buf bytes.Buffer
	if err := png.Encode(&buf, img); err != nil {
		panic(err)
	}
	return buf.Bytes()
}

// buildICO assembles PNG-compressed entries, which Windows has supported
// since Vista. Order is preserved in the directory.
func buildICO(sizes []int, pngs map[int][]byte) []byte {
	var buf bytes.Buffer
	binary.Write(&buf, binary.LittleEndian, uint16(0)) // reserved
	binary.Write(&buf, binary.LittleEndian, uint16(1)) // type: icon
	binary.Write(&buf, binary.LittleEndian, uint16(len(sizes)))
	offset := 6 + 16*len(sizes)
	for _, size := range sizes {
		data := pngs[size]
		dim := uint8(size)
		if size >= 256 {
			dim = 0 // 0 means 256 in the ICO directory
		}
		buf.Write([]byte{dim, dim, 0, 0})
		binary.Write(&buf, binary.LittleEndian, uint16(1))  // color planes
		binary.Write(&buf, binary.LittleEndian, uint16(32)) // bits per pixel
		binary.Write(&buf, binary.LittleEndian, uint32(len(data)))
		binary.Write(&buf, binary.LittleEndian, uint32(offset))
		offset += len(data)
	}
	for _, size := range sizes {
		buf.Write(pngs[size])
	}
	return buf.Bytes()
}

// render draws the icon at size×size pixels: a blue rounded square with two
// interlocking chain links, the "tunnel" between two machines. Shapes are
// signed distance functions in a 256 unit space, so edges stay clean at any
// size without supersampling.
func render(size int) *image.NRGBA {
	const (
		canvas = 256.0
		center = canvas / 2
		half   = 128.0 // the square reaches the canvas edge
		corner = 58.0
	)
	unit := canvas / float64(size)
	img := image.NewNRGBA(image.Rect(0, 0, size, size))
	for py := range size {
		for px := range size {
			x := (float64(px)+0.5)*unit - center
			y := (float64(py)+0.5)*unit - center
			bg := coverage(sdRoundRect(x, y, half, corner), unit)
			// Diagonal gradient, #3b82f6 to #6366f1.
			t := (x + y + canvas) / (2 * canvas)
			r, g, b := lerp(0x3b, 0x63, t), lerp(0x82, 0x66, t), lerp(0xf6, 0xf1, t)
			fg := coverage(sdChain(x, y), unit) * bg
			r, g, b = lerp(r, 255, fg), lerp(g, 255, fg), lerp(b, 255, fg)
			img.SetNRGBA(px, py, color.NRGBA{uint8(r + 0.5), uint8(g + 0.5), uint8(b + 0.5), uint8(bg*255 + 0.5)})
		}
	}
	return img
}

// coverage converts a signed distance to the fraction of the pixel covered.
func coverage(d, unit float64) float64 {
	c := 0.5 - d/unit
	return math.Max(0, math.Min(1, c))
}

func lerp(a, b, t float64) float64 { return a + (b-a)*t }

func sdRoundRect(x, y, half, r float64) float64 {
	qx := math.Abs(x) - half + r
	qy := math.Abs(y) - half + r
	return math.Hypot(math.Max(qx, 0), math.Max(qy, 0)) + math.Min(math.Max(qx, qy), 0) - r
}

// sdChain is the union of two links along the main diagonal.
func sdChain(x, y float64) float64 {
	return math.Min(sdLink(x, y, -33), sdLink(x, y, 33))
}

// sdLink is one stadium-shaped ring, centred offset units along the main
// diagonal and tilted by 45°.
func sdLink(x, y, offset float64) float64 {
	const inv = math.Sqrt2 / 2
	x, y = x-offset, y-offset
	lx, ly := (x+y)*inv, (y-x)*inv // rotate by -45°
	px := math.Max(math.Abs(lx)-26, 0)
	ring := math.Hypot(px, ly) - 30
	return math.Abs(ring) - 11 // stroke centred on the capsule's outline
}
