package emulator

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"hash/crc32"
	"image"
	"image/color"
	"io"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

const flatROI = `{"version":"flat","corners":[[0,0],[1,0],[1,1],[0,1]]}`
const fixedTime = "2026-12-26T06:00:00Z"

func fixtureFile(t *testing.T, path, text string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(text), 0600); err != nil {
		t.Fatal(err)
	}
}

func TestUnitCalibrationAndGrid(t *testing.T) {
	for _, text := range []string{`[]`, `{}`, `{"version":"x","corners":[[0,0],[1,0],[1,1]]}`, strings.Replace(flatROI, "[0,0]", "[null,0]", 1), strings.Replace(flatROI, "[0,0]", "[-1,0]", 1), strings.Replace(flatROI, "[0,0]", "[1,1]", 1), strings.TrimSuffix(flatROI, "}") + `,"excluded_cells":null}`, strings.TrimSuffix(flatROI, "}") + `,"excluded_cells":[[4,2]]}`} {
		if _, err := parseCalibration([]byte(text)); err == nil {
			t.Errorf("accepted %s", text)
		}
	}
	c, err := parseCalibration([]byte(strings.TrimSuffix(flatROI, "}") + `,"excluded_cells":[[3,3]]}`))
	if err != nil {
		t.Fatal(err)
	}
	img := image.NewRGBA(image.Rect(0, 0, 270, 270))
	fill(img, img.Bounds(), color.RGBA{71, 107, 144, 255})
	fill(img, image.Rect(0, 0, 45, 90), color.RGBA{238, 238, 238, 255})
	fill(img, image.Rect(45, 0, 60, 90), color.RGBA{0, 0, 0, 255})
	fill(img, image.Rect(0, 90, 90, 180), color.RGBA{0, 0, 0, 255})
	cells := estimate(img, c)
	if cells[0].Snow == nil || *cells[0].Snow != .6 || cells[0].Valid != .8333 || cells[1].Snow == nil || *cells[1].Snow != 0 || cells[3].Snow != nil || cells[8].Snow != nil {
		t.Fatalf("unexpected coverage: %+v", cells)
	}
	p := filepath.Join(t.TempDir(), "roi.json")
	if _, err := readCalibration(p); err == nil {
		t.Fatal("missing calibration accepted")
	}
	fixtureFile(t, p, flatROI)
	if _, err := readCalibration(p); err != nil {
		t.Fatal(err)
	}
}

func TestUnitHTTPErrors(t *testing.T) {
	stamp, _ := normalizeTime(fixedTime)
	r := replay{device: "roof-01", start: stamp, calibration: demoCalibration}
	tests := []struct {
		method, path, host, origin string
		status                     int
	}{
		{"GET", "/healthz", "", defaultOrigin, 200},
		{"GET", "/bad", "", "", 404},
		{"POST", "/healthz", "", "", 405},
		{"GET", "/api/v1/preview?frame=latest", "", "", 200},
		{"GET", "/api/v1/preview?frame=99", "", "", 404},
		{"GET", "/api/v1/preview?frame=0&frame=1", "", "", 400},
		{"GET", "/api/v1/preview?frame=x", "", "", 400},
		{"GET", "/api/v1/preview?frame=10000", "", "", 400},
		{"GET", "/api/v1/preview", "remote.invalid:9999", "", 403},
		{"GET", "/api/v1/preview", "", "http://remote.invalid:80", 403},
	}
	for _, tt := range tests {
		req := httptest.NewRequest(tt.method, "http://127.0.0.1:8781"+tt.path, nil)
		if tt.host != "" {
			req.Host = tt.host
		}
		if tt.origin != "" {
			req.Header.Set("Origin", tt.origin)
		}
		res := httptest.NewRecorder()
		newHandler(r, defaultOrigin).ServeHTTP(res, req)
		if res.Code != tt.status {
			t.Errorf("%s %s: %d, want %d", tt.method, tt.path, res.Code, tt.status)
		}
	}
	bad := replay{device: r.device, start: stamp, calibration: demoCalibration, video: &video{path: "/missing.mkv", count: 1}}
	res := httptest.NewRecorder()
	newHandler(bad, defaultOrigin).ServeHTTP(res, httptest.NewRequest("GET", "http://localhost:8781/api/v1/preview", nil))
	if res.Code != 422 {
		t.Fatal(res.Code)
	}
}

func TestUnitArgumentsAndTimeline(t *testing.T) {
	for _, args := range [][]string{{"--origin", "http://127.0.0.1:x"}, {"--host", "api.localhost"}, {"--port", "65536"}, {"--device-id", "bad id"}, {"--video", "video"}, {"--captures", "capture"}, {"--roi", "roi"}, {"extra"}, {"--unknown"}} {
		if err := RunPreview(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	for _, args := range [][]string{{"--capture-start", "not a timestamp"}, {"--captures", "missing", "--roi", "missing"}} {
		o, err := previewOptions(args, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := o.source(t.Context()); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	stamp, err := normalizeTime("2026-12-26T15:00:00+09:00")
	if err != nil || stamp.Format(time.RFC3339) != fixedTime {
		t.Fatal(stamp, err)
	}
	packets := []byte(`{"packets":[{"pts_time":"2.010"},{"pts_time":"1.010"},{}]}`)
	if n, err := videoFrameCount(packets, "0.010"); n != 3 || err != nil {
		t.Fatal(n, err)
	}
	for _, pair := range [][2]string{{"no-json", ""}, {`{}`, "bad"}, {`{"packets":[{}]}`, ""}, {`{"packets":[{"pts_time":"9000"}]}`, ""}} {
		if _, err := videoFrameCount([]byte(pair[0]), pair[1]); err == nil {
			t.Errorf("accepted %v", pair)
		}
	}
}

type memoryPort struct {
	*bytes.Reader
	makeResponse func(string) ([]byte, error)
}

func (p *memoryPort) ResetInputBuffer() error { return nil }
func (p *memoryPort) Close() error            { return nil }
func (p *memoryPort) Write(msg []byte) (int, error) {
	if len(msg) != 10 || msg[0] != 'F' || msg[9] != '\n' {
		return 0, errors.New("invalid request")
	}
	data, err := p.makeResponse(string(msg[1:9]))
	p.Reader = bytes.NewReader(data)
	return len(msg), err
}

func response(token string, width uint16, corrupt bool) []byte {
	pixels := make([]byte, frameWidth*frameHeight*2)
	pixels[1] = 0xf8
	packet := []byte("RA8F" + token)
	packet = binary.LittleEndian.AppendUint16(packet, width)
	packet = binary.LittleEndian.AppendUint16(packet, frameHeight)
	checksum := crc32.ChecksumIEEE(pixels)
	if corrupt {
		checksum++
	}
	packet = binary.LittleEndian.AppendUint32(packet, checksum)
	return append(packet, pixels...)
}

func TestUnitUARTAndCapture(t *testing.T) {
	for _, item := range []struct {
		width   uint16
		corrupt bool
		want    string
	}{{frameWidth, false, ""}, {9, false, "dimensions"}, {frameWidth, true, "checksum"}} {
		port := &memoryPort{makeResponse: func(token string) ([]byte, error) {
			stale := []byte("boot log\r\nRA8F00000000")
			stale = append(stale, make([]byte, 8)...)
			return append(stale, response(token, item.width, item.corrupt)...), nil
		}}
		img, stamp, err := takeFrame(t.Context(), port)
		if item.want != "" {
			if err == nil || !strings.Contains(err.Error(), item.want) {
				t.Fatal(err)
			}
			continue
		}
		if err != nil {
			t.Fatal(err)
		}
		if r, g, b, _ := img.At(0, 0).RGBA(); r != 65535 || g != 0 || b != 0 {
			t.Fatal(r, g, b)
		}
		dir := t.TempDir()
		meta := Metadata{DeviceID: "roof-01", Source: "measured", ObservedAt: stamp, SessionID: randomID(16), CaptureID: randomID(16)}
		path, err := saveCapture(dir, 0, img, meta)
		if err != nil {
			t.Fatal(err)
		}
		if _, got, err := readCapture(path); err != nil || got != meta {
			t.Fatal(got, err)
		}
		if err := os.Symlink(path, filepath.Join(dir, "0001.png")); err != nil {
			t.Fatal(err)
		}
		if _, _, err := readCapture(filepath.Join(dir, "0001.png")); err == nil {
			t.Fatal("accepted symlink")
		}
		if _, err := (captures{directory: dir, calibration: demoCalibration}).Frame(t.Context(), 0); err != nil {
			t.Fatal(err)
		}
		if _, err := (captures{directory: dir, calibration: demoCalibration}).Frame(t.Context(), 9); !errors.Is(err, errFrameRange) {
			t.Fatal(err)
		}
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := readExact(ctx, bytes.NewReader(nil), make([]byte, 1)); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
	if err := readExact(t.Context(), bytes.NewReader(nil), make([]byte, 1)); !errors.Is(err, io.EOF) {
		t.Fatal(err)
	}
	var stdout bytes.Buffer
	dir := filepath.Join(t.TempDir(), "session")
	port := &memoryPort{makeResponse: func(token string) ([]byte, error) { return response(token, frameWidth, false), nil }}
	args := []string{"--port", "fixture", "--output", dir, "--device-id", "roof-01", "--count", "2", "--interval", "0"}
	open := func(string) (serialPort, error) { return port, nil }
	if err := captureArgs(t.Context(), args, &stdout, io.Discard, open); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(stdout.String(), "0001.png") {
		t.Fatal(stdout.String())
	}
	if err := captureArgs(t.Context(), args, &stdout, io.Discard, open); err == nil {
		t.Fatal("accepted existing session directory")
	}
	if err := captureArgs(t.Context(), append(args, "--count", "0"), &stdout, io.Discard, open); err == nil {
		t.Fatal("accepted zero frames")
	}
	if err := captureArgs(t.Context(), []string{}, &stdout, io.Discard, open); err == nil {
		t.Fatal("accepted missing arguments")
	}
}

func exerciseFSPFixtures(t *testing.T) {
	t.Helper()
	root := t.TempDir()
	dir := filepath.Join(root, "example_projects/ek_ra8p1/mipi_csi/mipi_csi_ek_ra8p1_ep")
	overlay := filepath.Join(root, "overlay")
	for _, name := range []string{"renesas_capture_app.c", "frame_wire.c", "frame_wire.h"} {
		fixtureFile(t, filepath.Join(overlay, name), name)
	}
	for i, base := range []string{"e2studio", "vscode/mipi_csi_ek_ra8p1_ep_cmakebuild"} {
		fixtureFile(t, filepath.Join(dir, base, "src/mipi_csi_ep.c"), "#include \"mipi_csi_ep.h\"\n                gp_next_buffer = p_args->p_buffer;\n")
		fixtureFile(t, filepath.Join(dir, base, "configuration.xml"), `<item id="config.bsp.fsp.dcache" value="config.bsp.fsp.dcache.enabled"/>`)
		fixtureFile(t, filepath.Join(dir, base, "CMakeLists.txt"), "project(fsp)\n")
		fixtureFile(t, filepath.Join(dir, base, "build/sample.hex"), "firmware")
		output := filepath.Join(root, base+"-result")
		if err := os.MkdirAll(filepath.Dir(output), 0755); err != nil {
			t.Fatal(err)
		}
		if err := prepareFiles(root, output, overlay, i == 1); err != nil {
			t.Fatal(err)
		}
		patched, err := os.ReadFile(filepath.Join(output, "src/mipi_csi_ep.c"))
		if err != nil || !strings.Contains(string(patched), "ek_camera_on_frame(p_args->p_buffer)") {
			t.Fatal(err, string(patched))
		}
		if _, err := os.Stat(filepath.Join(output, "build/sample.hex")); !errors.Is(err, os.ErrNotExist) {
			t.Fatal(err)
		}
		if err := prepareFiles(root, output, overlay, i == 1); err == nil {
			t.Fatal("overwrote existing output")
		}
	}
	if _, err := replaceOnce("duplicated duplicated", "duplicated", "replacement"); err == nil {
		t.Fatal("patched ambiguous anchor")
	}
	if err := RunPrepare(nil, io.Discard); err == nil {
		t.Fatal("accepted missing paths")
	}
	if err := RunPrepare([]string{root, filepath.Join(root, "not-a-git-repo")}, io.Discard); err == nil {
		t.Fatal("accepted missing source revision")
	}
}

func TestUnitFSP(t *testing.T) { exerciseFSPFixtures(t) }

func decodePreview(t *testing.T, r io.Reader) Preview {
	t.Helper()
	var p Preview
	if err := json.NewDecoder(r).Decode(&p); err != nil {
		t.Fatal(err)
	}
	return p
}

func TestUnitSourceSelection(t *testing.T) {
	dir := t.TempDir()
	roi := filepath.Join(dir, "calibration.json")
	fixtureFile(t, roi, flatROI)
	for _, args := range [][]string{
		{"--video", filepath.Join(dir, "missing.mkv"), "--roi", roi, "--capture-start", fixedTime},
		{"--captures", roi, "--roi", roi},
		{"--captures", filepath.Join(dir, "missing"), "--roi", roi},
	} {
		parsed, err := previewOptions(args, io.Discard)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := parsed.source(t.Context()); err == nil {
			t.Errorf("accepted %v", args)
		}
	}
	parsed, err := previewOptions([]string{"--captures", dir, "--roi", roi}, io.Discard)
	if err != nil {
		t.Fatal(err)
	}
	source, err := parsed.source(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := source.Frame(t.Context(), -1); !errors.Is(err, errFrameRange) {
		t.Fatal(err)
	}
}
