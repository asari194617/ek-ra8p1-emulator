package emulator

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/color"
	"image/draw"
	"image/png"
	"math"
	"os"
	"strings"
	"time"
)

const gridSize = 270

type point struct{ x, y float64 }

type calibration struct {
	Version  string
	Corners  [4]point
	Excluded map[[2]int]bool
}

var demoCalibration = calibration{
	Version:  "synthetic-roof-v1",
	Corners:  [4]point{{.25, .27}, {.75, .27}, {.91, .83}, {.09, .83}},
	Excluded: map[[2]int]bool{{3, 3}: true},
}

func parseCalibration(data []byte) (calibration, error) {
	var raw struct {
		Version  string          `json:"version"`
		Corners  [][]*float64    `json:"corners"`
		Excluded json.RawMessage `json:"excluded_cells"`
	}
	if err := json.Unmarshal(data, &raw); err != nil {
		return calibration{}, err
	}
	if strings.TrimSpace(raw.Version) == "" || len([]rune(raw.Version)) > 64 || len(raw.Corners) != 4 {
		return calibration{}, errors.New("calibration needs a version and four corners")
	}
	c := calibration{Version: raw.Version, Excluded: make(map[[2]int]bool)}
	for i, p := range raw.Corners {
		if len(p) != 2 || p[0] == nil || p[1] == nil || *p[0] < 0 || *p[0] > 1 || *p[1] < 0 || *p[1] > 1 {
			return calibration{}, errors.New("corner coordinates must be normalized to 0–1")
		}
		c.Corners[i] = point{*p[0], *p[1]}
	}
	for i, a := range c.Corners {
		b, d := c.Corners[(i+1)%4], c.Corners[(i+2)%4]
		if (b.x-a.x)*(d.y-b.y)-(b.y-a.y)*(d.x-b.x) <= 1e-5 {
			return calibration{}, errors.New("corners must form a clockwise convex quadrilateral")
		}
	}
	if len(raw.Excluded) > 0 {
		var cells [][]int
		if err := json.Unmarshal(raw.Excluded, &cells); err != nil || cells == nil {
			return calibration{}, errors.New("excluded_cells must be an array")
		}
		for _, p := range cells {
			if len(p) != 2 || p[0] < 1 || p[0] > 3 || p[1] < 1 || p[1] > 3 {
				return calibration{}, errors.New("excluded cells must be [row, column], each 1–3")
			}
			c.Excluded[[2]int{p[0], p[1]}] = true
		}
	}
	return c, nil
}

func readCalibration(path string) (calibration, error) {
	if path == "" {
		return demoCalibration, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return calibration{}, err
	}
	return parseCalibration(data)
}

func (c calibration) points(r image.Rectangle) [4]point {
	out := c.Corners
	for i, p := range out {
		out[i] = point{p.x*float64(r.Dx()) + float64(r.Min.X), p.y*float64(r.Dy()) + float64(r.Min.Y)}
	}
	return out
}

func projection(p [4]point) func(float64, float64) point {
	a, b, c, d := p[0], p[1], p[2], p[3]
	dx1, dy1, dx2, dy2 := b.x-c.x, b.y-c.y, d.x-c.x, d.y-c.y
	sx, sy := a.x-b.x+c.x-d.x, a.y-b.y+c.y-d.y
	det := dx1*dy2 - dx2*dy1
	g, h := (sx*dy2-dx2*sy)/det, (dx1*sy-sx*dy1)/det
	return func(x, y float64) point {
		x, y = x/gridSize, y/gridSize
		den := 1 + g*x + h*y
		return point{(a.x + (b.x-a.x+g*b.x)*x + (d.x-a.x+h*d.x)*y) / den, (a.y + (b.y-a.y+g*b.y)*x + (d.y-a.y+h*d.y)*y) / den}
	}
}

func sample(img image.Image, p point) (int, int, int) {
	// Pixel centers are offset by half a pixel, as in the camera preview transform.
	x, y := p.x-.5, p.y-.5
	i, j := int(math.Floor(x)), int(math.Floor(y))
	u, v := x-float64(i), y-float64(j)
	var r, g, b float64
	bounds := img.Bounds()
	for dy, wy := range [2]float64{1 - v, v} {
		for dx, wx := range [2]float64{1 - u, u} {
			px := min(max(i+dx, bounds.Min.X), bounds.Max.X-1)
			py := min(max(j+dy, bounds.Min.Y), bounds.Max.Y-1)
			cr, cg, cb, _ := img.At(px, py).RGBA()
			w := wx * wy / 257
			r, g, b = r+float64(cr)*w, g+float64(cg)*w, b+float64(cb)*w
		}
	}
	return int(r + .5), int(g + .5), int(b + .5)
}

type Cell struct {
	Row    int      `json:"row"`
	Column int      `json:"column"`
	Valid  float64  `json:"valid_fraction"`
	Snow   *float64 `json:"snow_fraction"`
}

func estimate(img image.Image, c calibration) []Cell {
	const side = gridSize / 3
	project := projection(c.points(img.Bounds()))
	cells := make([]Cell, 0, 9)
	for row := range 3 {
		for col := range 3 {
			cell := Cell{Row: row + 1, Column: col + 1}
			valid, snow := 0, 0
			if !c.Excluded[[2]int{cell.Row, cell.Column}] {
				for y := row * side; y < (row+1)*side; y++ {
					for x := col * side; x < (col+1)*side; x++ {
						r, g, b := sample(img, project(float64(x)+.5, float64(y)+.5))
						dark, bright := min(r, g, b), max(r, g, b)
						if bright >= 35 {
							valid++
							if dark >= 180 && bright-dark <= 45 {
								snow++
							}
						}
					}
				}
			}
			cell.Valid = rounded(float64(valid) / (side * side))
			if valid >= side*side/2 {
				value := rounded(float64(snow) / float64(valid))
				cell.Snow = &value
			}
			cells = append(cells, cell)
		}
	}
	return cells
}

func rounded(n float64) float64 { return math.RoundToEven(n*10000) / 10000 }

func fill(img *image.RGBA, rect image.Rectangle, c color.RGBA) {
	draw.Draw(img, rect, image.NewUniform(c), image.Point{}, draw.Src)
}

func polygon(img *image.RGBA, points []point, c color.RGBA) {
	for y := img.Rect.Min.Y; y < img.Rect.Max.Y; y++ {
		row := float64(y) + .5
		lo, hi := math.Inf(1), math.Inf(-1)
		for i, a := range points {
			b := points[(i+1)%len(points)]
			if (a.y <= row && b.y > row) || (b.y <= row && a.y > row) {
				x := a.x + (row-a.y)*(b.x-a.x)/(b.y-a.y)
				lo, hi = min(lo, x), max(hi, x)
			}
		}
		if lo < hi {
			fill(img, image.Rect(int(math.Ceil(lo-.5)), y, int(math.Ceil(hi-.5)), y+1), c)
		}
	}
}

func line(img *image.RGBA, a, b point, c color.RGBA, width int) {
	steps := max(1, int(math.Ceil(max(math.Abs(b.x-a.x), math.Abs(b.y-a.y)))))
	for i := 0; i <= steps; i++ {
		f := float64(i) / float64(steps)
		x, y := int(math.Round(a.x+(b.x-a.x)*f))-width/2, int(math.Round(a.y+(b.y-a.y)*f))-width/2
		fill(img, image.Rect(x, y, x+width, y+width), c)
	}
}

func syntheticFrame(index int) image.Image {
	img := image.NewRGBA(image.Rect(0, 0, 720, 480))
	fill(img, img.Rect, color.RGBA{186, 201, 212, 255})
	fill(img, image.Rect(0, 242, 720, 480), color.RGBA{99, 119, 122, 255})
	fill(img, image.Rect(35, 78, 235, 314), color.RGBA{127, 140, 133, 255})
	polygon(img, []point{{30, 84}, {130, 28}, {245, 84}}, color.RGBA{62, 81, 94, 255})
	for _, r := range []image.Rectangle{image.Rect(55, 104, 112, 173), image.Rect(147, 103, 212, 173)} {
		fill(img, r, color.RGBA{70, 89, 101, 255})
		fill(img, r.Inset(4), color.RGBA{210, 223, 223, 255})
	}
	for _, r := range []image.Rectangle{image.Rect(119, 312, 139, 432), image.Rect(574, 312, 595, 432)} {
		fill(img, r, color.RGBA{68, 86, 99, 255})
	}
	points := demoCalibration.points(img.Rect)
	project := projection(points)
	polygon(img, points[:], color.RGBA{78, 109, 130, 255})
	for x := 15.; x < gridSize; x += 15 {
		line(img, project(x, 0), project(x, gridSize), color.RGBA{89, 120, 139, 255}, 1)
	}
	for _, patch := range [][]point{
		{{0, 0}, {158, 0}, {147, 42}, {108, 72}, {48, 61}, {0, 85}},
		{{0, 95}, {55, 91}, {92, 109}, {87, 159}, {51, 209}, {0, 198}},
		{{99, 181}, {180, 149}, {216, 163}, {201, 204}, {114, 215}},
	} {
		for i, p := range patch {
			patch[i] = project(min(gridSize, p.x+float64(index)*7), p.y)
		}
		polygon(img, patch, color.RGBA{232, 240, 244, 255})
	}
	polygon(img, []point{project(180, 180), project(270, 180), project(270, 270), project(180, 270)}, color.RGBA{21, 34, 42, 255})
	return img
}

type Metadata struct {
	DeviceID   string `json:"device_id"`
	Source     string `json:"source"`
	ObservedAt string `json:"observed_at"`
	SessionID  string `json:"session_id,omitempty"`
	CaptureID  string `json:"capture_id,omitempty"`
}

type Preview struct {
	Metadata
	Schema      int    `json:"schema_version"`
	Footage     string `json:"footage"`
	Index       int    `json:"frame_index"`
	Count       int    `json:"frame_count"`
	Calibration string `json:"calibration_version"`
	Model       string `json:"model_version"`
	Cells       []Cell `json:"cells"`
	PNG         []byte `json:"image_png_base64"`
}

func preview(img image.Image, c calibration, index, count int, footage string, meta Metadata) (Preview, error) {
	marked := image.NewRGBA(img.Bounds())
	draw.Draw(marked, marked.Bounds(), img, img.Bounds().Min, draw.Src)
	points := c.points(img.Bounds())
	for i, p := range points {
		line(marked, p, points[(i+1)%4], color.RGBA{66, 213, 195, 255}, 3)
	}
	var pngImage bytes.Buffer
	if err := png.Encode(&pngImage, marked); err != nil {
		return Preview{}, err
	}
	return Preview{Metadata: meta, Schema: 1, Footage: footage, Index: index, Count: count, Calibration: c.Version, Model: "bright-neutral-v1", Cells: estimate(img, c), PNG: pngImage.Bytes()}, nil
}

var errFrameRange = errors.New("frame is outside this replay")

func resolveFrame(index, count int) (int, error) {
	if index == -1 {
		index = count - 1
	}
	if index < 0 || index >= count {
		return 0, errFrameRange
	}
	return index, nil
}

func normalizeTime(value string) (time.Time, error) {
	if !timestampPattern.MatchString(value) {
		return time.Time{}, fmt.Errorf("expected an RFC3339 timestamp with a UTC offset")
	}
	t, err := time.Parse(time.RFC3339Nano, value)
	return t.UTC(), err
}
