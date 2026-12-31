package emulator

import (
	"bufio"
	"bytes"
	"context"
	"fmt"
	"image/png"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func startPreview(t *testing.T, args ...string) string {
	t.Helper()
	ctx, cancel := context.WithCancel(t.Context())
	reader, writer := io.Pipe()
	done := make(chan error, 1)
	go func() {
		err := RunPreview(ctx, append([]string{"--port", "0"}, args...), writer, io.Discard)
		_ = writer.CloseWithError(err)
		done <- err
	}()
	t.Cleanup(func() {
		cancel()
		_ = reader.Close()
		select {
		case err := <-done:
			if err != nil {
				t.Error(err)
			}
		case <-time.After(5 * time.Second):
			t.Error("preview did not stop")
		}
	})
	line, err := bufio.NewReader(reader).ReadString('\n')
	if err != nil {
		t.Fatal(err)
	}
	return strings.TrimSpace(strings.TrimPrefix(line, "EK-RA8P1 preview API on "))
}

func request(t *testing.T, base, path string, status int) Preview {
	t.Helper()
	client := http.Client{Timeout: 10 * time.Second}
	res, err := client.Get(base + path)
	if err != nil {
		t.Fatal(err)
	}
	defer res.Body.Close()
	if res.StatusCode != status {
		data, _ := io.ReadAll(res.Body)
		t.Fatalf("%s: got %d, wanted %d: %s", path, res.StatusCode, status, data)
	}
	if status != 200 || path == "/healthz" {
		return Preview{}
	}
	return decodePreview(t, res.Body)
}

func TestIntegrationSyntheticCLI(t *testing.T) {
	base := startPreview(t, "--capture-start", fixedTime)
	request(t, base, "/healthz", 200)
	first := request(t, base, "/api/v1/preview", 200)
	last := request(t, base, "/api/v1/preview?frame=latest", 200)
	if last.Index != 3 || last.Count != 4 || last.Footage != "synthetic" || last.ObservedAt != "2026-12-26T06:00:03Z" || last.Snowless() != 1 || bytes.Equal(last.PNG, first.PNG) {
		t.Fatalf("unexpected preview: %d %d %s %s", last.Index, last.Count, last.Footage, last.ObservedAt)
	}
	img, err := png.Decode(bytes.NewReader(last.PNG))
	if err != nil || img.Bounds().Dx() != 720 || img.Bounds().Dy() != 480 {
		t.Fatal("invalid PNG", err)
	}
	for path, status := range map[string]int{"/missing": 404, "/api/v1/preview?frame=8": 404, "/api/v1/preview?frame=": 400, "/api/v1/preview?frame=0&x=1": 400, "/api/v1/preview?frame=a": 400, "/api/v1/preview?frame=123456": 400} {
		request(t, base, path, status)
	}
	for _, tc := range []struct {
		method, origin string
		status         int
	}{{"GET", defaultOrigin, 200}, {"GET", "https://remote.invalid", 403}, {"POST", "", 405}} {
		q, err := http.NewRequest(tc.method, base+"/healthz", nil)
		if err != nil {
			t.Fatal(err)
		}
		q.Header.Set("Origin", tc.origin)
		r, err := http.DefaultClient.Do(q)
		if err != nil {
			t.Fatal(err)
		}
		_ = r.Body.Close()
		if r.StatusCode != tc.status {
			t.Fatal(r.StatusCode)
		}
		if tc.origin == defaultOrigin && r.Header.Get("Access-Control-Allow-Origin") != tc.origin {
			t.Fatal("missing CORS header")
		}
	}
}

func (p Preview) Snowless() int {
	n := 0
	for _, c := range p.Cells {
		if c.Snow == nil {
			n++
		}
	}
	return n
}

func command(t *testing.T, name string, args ...string) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	if output, err := exec.CommandContext(ctx, name, args...).CombinedOutput(); err != nil {
		t.Fatalf("%s: %v\n%s", name, err, output)
	}
}

func TestIntegrationRecording(t *testing.T) {
	dir := t.TempDir()
	recording := filepath.Join(dir, "input.mkv")
	roi := filepath.Join(dir, "roi.json")
	fixtureFile(t, roi, flatROI)
	command(t, "ffmpeg", "-v", "error", "-f", "lavfi", "-i", "color=c=white:s=320x240:r=30000/1001:d=2", "-vf", "drawbox=x=0:y=0:w=iw:h=ih:color=steelblue:t=fill:enable='gte(t,0.9)'", "-c:v", "ffv1", recording)
	base := startPreview(t, "--device-id", "camera-02", "--capture-start", fixedTime, "--video", recording, "--roi", roi)
	first := request(t, base, "/api/v1/preview", 200)
	last := request(t, base, "/api/v1/preview?frame=latest", 200)
	if last.Footage != "recording" || last.Count != 2 || last.ObservedAt != "2026-12-26T06:00:01.001Z" || last.DeviceID != "camera-02" {
		t.Fatal(last.Footage, last.Count, last.ObservedAt, last.DeviceID)
	}
	if *first.Cells[0].Snow != 1 || *last.Cells[0].Snow != 0 {
		t.Fatal("expected white to blue transition")
	}
	if err := os.Remove(recording); err != nil {
		t.Fatal(err)
	}
	request(t, base, "/api/v1/preview", 422)
	if err := RunPreview(t.Context(), []string{"--capture-start", fixedTime, "--video", recording, "--roi", roi}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted missing recording")
	}
}

func TestIntegrationFirmwareFrame(t *testing.T) {
	dir := t.TempDir()
	fixture := filepath.Join(dir, "board-fixture")
	roi := filepath.Join(dir, "roi.json")
	session := filepath.Join(dir, "captures")
	fixtureFile(t, roi, flatROI)
	command(t, "cc", "-std=c11", "-Wall", "-Wextra", "-Werror", "-I../../firmware", "../../firmware/frame_wire.c", "../../tests/board_fixture.c", "-o", fixture)
	open := func(string) (serialPort, error) {
		return &memoryPort{makeResponse: func(token string) ([]byte, error) {
			frame, err := exec.CommandContext(t.Context(), fixture, token).Output()
			if err != nil {
				return nil, err
			}
			prefix := append([]byte("board boot\nRA8F00000000"), make([]byte, 8)...)
			return append(prefix, frame...), nil
		}}, nil
	}
	args := []string{"--port", "firmware-fixture", "--output", session, "--device-id", "board-01", "--source", "measured", "--count", "2", "--interval", "0"}
	if err := captureArgs(t.Context(), args, io.Discard, io.Discard, open); err != nil {
		t.Fatal(err)
	}
	base := startPreview(t, "--captures", session, "--roi", roi)
	result := request(t, base, "/api/v1/preview?frame=latest", 200)
	if result.Source != "measured" || result.Footage != "capture" || result.DeviceID != "board-01" || result.Index != 1 || result.Count != 2 || !sessionPattern.MatchString(result.CaptureID) {
		t.Fatal("capture metadata was not preserved")
	}
	if *result.Cells[0].Snow < .7 {
		t.Fatal("fixture snow patch was not transported")
	}
	fixtureFile(t, filepath.Join(session, "0002.png"), "malformed image")
	request(t, base, "/api/v1/preview?frame=latest", 422)
	if err := captureArgs(t.Context(), append(args, "--count", "0"), io.Discard, io.Discard, open); err == nil {
		t.Fatal("accepted invalid capture arguments")
	}
	if err := RunCapture(t.Context(), []string{"--port", filepath.Join(dir, "absent"), "--output", filepath.Join(dir, "new"), "--device-id", "board-01"}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted missing serial port")
	}
}

func TestIntegrationInvalidInputs(t *testing.T) {
	for _, args := range [][]string{{"--host", "external"}, {"--origin", "https://outside.invalid"}, {"--port", "65536"}, {"--device-id", "bad ID"}, {"--video", "file"}, {"--roi", "file"}, {"--capture-start", "invalid"}, {"position"}, {"--unrecognized"}} {
		if err := RunPreview(t.Context(), args, io.Discard, io.Discard); err == nil {
			t.Error(fmt.Sprint("accepted ", args))
		}
	}
	dir := t.TempDir()
	roi := filepath.Join(dir, "roi.json")
	for _, body := range []string{"not JSON", `{"version":"flat","corners":[[0,0],[1,0],[0,1],[1,1]]}`, strings.TrimSuffix(flatROI, "}") + `,"excluded_cells":[[9,1]]}`} {
		fixtureFile(t, roi, body)
		if err := RunPreview(t.Context(), []string{"--roi", roi, "--captures", dir}, io.Discard, io.Discard); err == nil {
			t.Fatal("accepted invalid calibration")
		}
	}
	fixtureFile(t, roi, flatROI)
	if err := RunPreview(t.Context(), []string{"--roi", roi, "--captures", roi}, io.Discard, io.Discard); err == nil {
		t.Fatal("accepted ordinary file as a directory")
	}
}

func TestIntegrationFSPOverlay(t *testing.T) { exerciseFSPFixtures(t) }
