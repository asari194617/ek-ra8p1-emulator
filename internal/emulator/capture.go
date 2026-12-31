package emulator

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"hash/crc32"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"go.bug.st/serial"
)

const (
	frameWidth     = 256
	frameHeight    = 150
	maxCaptureSize = 2 * 1024 * 1024
)

var sessionPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)
var framePreamble = []byte("RA8F")

type serialPort interface {
	io.ReadWriteCloser
	ResetInputBuffer() error
}

func readExact(ctx context.Context, port io.Reader, data []byte) error {
	for len(data) > 0 {
		if err := ctx.Err(); err != nil {
			return fmt.Errorf("waiting for EK-RA8P1 frame: %w", err)
		}
		n, err := port.Read(data)
		data = data[n:]
		if len(data) == 0 {
			return nil
		}
		if err != nil {
			return err
		}
	}
	return nil
}

func randomID(size int) string {
	data := make([]byte, size)
	_, _ = rand.Read(data)
	return hex.EncodeToString(data)
}

func takeFrame(ctx context.Context, port serialPort) (image.Image, string, error) {
	request := randomID(4)
	if err := port.ResetInputBuffer(); err != nil {
		return nil, "", err
	}
	n, err := io.WriteString(port, "F"+request+"\n")
	if err != nil {
		return nil, "", err
	}
	if n != 10 {
		return nil, "", io.ErrShortWrite
	}
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var window [4]byte
	var header [16]byte
	for {
		copy(window[:], window[1:])
		if err := readExact(ctx, port, window[3:]); err != nil {
			return nil, "", err
		}
		if !bytes.Equal(window[:], framePreamble) {
			continue
		}
		if err := readExact(ctx, port, header[:]); err != nil {
			return nil, "", err
		}
		if string(header[:8]) == request {
			break
		}
		clear(window[:])
	}
	if binary.LittleEndian.Uint16(header[8:10]) != frameWidth || binary.LittleEndian.Uint16(header[10:12]) != frameHeight {
		return nil, "", errors.New("unexpected EK-RA8P1 frame dimensions")
	}
	// Timestamp the matching header before the full frame is transferred.
	observed := time.Now().UTC().Truncate(time.Microsecond).Format(time.RFC3339Nano)
	data := make([]byte, frameWidth*frameHeight*2)
	if err := readExact(ctx, port, data); err != nil {
		return nil, "", err
	}
	if crc32.ChecksumIEEE(data) != binary.LittleEndian.Uint32(header[12:]) {
		return nil, "", errors.New("EK-RA8P1 frame checksum mismatch")
	}
	img := image.NewRGBA(image.Rect(0, 0, frameWidth, frameHeight))
	for i := range frameWidth * frameHeight {
		pixel := binary.LittleEndian.Uint16(data[2*i:])
		r, g, b := uint8(pixel>>11), uint8(pixel>>5&63), uint8(pixel&31)
		img.SetRGBA(i%frameWidth, i/frameWidth, color.RGBA{uint8(int(r) * 255 / 31), uint8(int(g) * 255 / 63), uint8(int(b) * 255 / 31), 255})
	}
	return img, observed, nil
}

var metadataPrefix = []byte("ek_ra8p1\x00\x00\x00\x00\x00")

func saveCapture(directory string, index int, img image.Image, meta Metadata) (string, error) {
	var encoded bytes.Buffer
	if err := png.Encode(&encoded, img); err != nil {
		return "", err
	}
	text, err := json.Marshal(meta)
	if err != nil {
		return "", err
	}
	payload := append(bytes.Clone(metadataPrefix), text...)
	chunk := binary.BigEndian.AppendUint32(nil, uint32(len(payload)))
	chunk = append(chunk, "iTXt"...)
	chunk = append(chunk, payload...)
	chunk = binary.BigEndian.AppendUint32(chunk, crc32.ChecksumIEEE(chunk[4:]))
	file, err := os.CreateTemp(directory, ".capture-")
	if err != nil {
		return "", err
	}
	defer os.Remove(file.Name())
	data := encoded.Bytes()
	// The fixed-size IHDR is the first PNG chunk and ends at offset 33.
	_, copyErr := io.Copy(file, io.MultiReader(bytes.NewReader(data[:33]), bytes.NewReader(chunk), bytes.NewReader(data[33:])))
	if err := errors.Join(copyErr, file.Close()); err != nil {
		return "", err
	}
	path := filepath.Join(directory, fmt.Sprintf("%04d.png", index))
	return path, os.Rename(file.Name(), path)
}

func findMetadata(data []byte) ([]byte, error) {
	for i := 8; i+12 <= len(data); {
		size := int(binary.BigEndian.Uint32(data[i:]))
		if size > len(data)-i-12 {
			return nil, errors.New("invalid PNG chunk")
		}
		kind := string(data[i+4 : i+8])
		payload := data[i+8 : i+8+size]
		if kind == "iTXt" && bytes.HasPrefix(payload, metadataPrefix) {
			return payload[len(metadataPrefix):], nil
		}
		i += 12 + size
	}
	return nil, errors.New("capture metadata is missing")
}

func readCapture(path string) (image.Image, Metadata, error) {
	var meta Metadata
	info, err := os.Lstat(path)
	if err != nil {
		return nil, meta, err
	}
	if !info.Mode().IsRegular() || info.Size() > maxCaptureSize {
		return nil, meta, errors.New("capture must be a small regular PNG")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, meta, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, maxCaptureSize+1))
	if err != nil {
		return nil, meta, err
	}
	config, err := png.DecodeConfig(bytes.NewReader(data))
	if err != nil || len(data) > maxCaptureSize || config.Width != frameWidth || config.Height != frameHeight || data[25] != 2 {
		return nil, meta, errors.New("invalid capture image")
	}
	img, err := png.Decode(bytes.NewReader(data))
	if err != nil {
		return nil, meta, err
	}
	text, err := findMetadata(data)
	if err != nil {
		return nil, meta, err
	}
	if err := json.Unmarshal(text, &meta); err != nil {
		return nil, meta, err
	}
	if !devicePattern.MatchString(meta.DeviceID) || (meta.Source != "simulation" && meta.Source != "measured") || !sessionPattern.MatchString(meta.SessionID) || !sessionPattern.MatchString(meta.CaptureID) {
		return nil, meta, errors.New("invalid capture metadata")
	}
	stamp, err := normalizeTime(meta.ObservedAt)
	if err != nil {
		return nil, meta, err
	}
	meta.ObservedAt = stamp.Format(time.RFC3339Nano)
	return img, meta, nil
}

type captures struct {
	directory   string
	calibration calibration
}

func (c captures) Frame(_ context.Context, index int) (Preview, error) {
	var paths []string
	files, err := os.ReadDir(c.directory)
	if err != nil {
		return Preview{}, err
	}
	for _, file := range files {
		if ok, _ := filepath.Match("[0-9][0-9][0-9][0-9].png", file.Name()); ok {
			paths = append(paths, filepath.Join(c.directory, file.Name()))
		}
	}
	index, err = resolveFrame(index, len(paths))
	if err != nil {
		return Preview{}, err
	}
	img, meta, err := readCapture(paths[index])
	if err != nil {
		return Preview{}, err
	}
	return preview(img, c.calibration, index, len(paths), "capture", meta)
}

func captureLoop(ctx context.Context, port serialPort, out io.Writer, directory, device, source string, count int, interval time.Duration) error {
	if err := os.Mkdir(directory, 0700); err != nil {
		return err
	}
	session := randomID(16)
	for i := range count {
		if i > 0 {
			timer := time.NewTimer(interval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return ctx.Err()
			case <-timer.C:
			}
		}
		img, stamp, err := takeFrame(ctx, port)
		if err != nil {
			return err
		}
		path, err := saveCapture(directory, i, img, Metadata{DeviceID: device, Source: source, ObservedAt: stamp, SessionID: session, CaptureID: randomID(16)})
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintln(out, path); err != nil {
			return err
		}
	}
	return nil
}

func captureArgs(ctx context.Context, args []string, out, errlog io.Writer, open func(string) (serialPort, error)) error {
	f := flag.NewFlagSet("ek-ra8p1-capture", flag.ContinueOnError)
	f.SetOutput(errlog)
	port := f.String("port", "", "J-Link virtual serial device")
	dir := f.String("output", "", "new capture session directory")
	device := f.String("device-id", "", "device ID")
	source := f.String("source", "simulation", "simulation or measured")
	count := f.Int("count", 1, "number of frames")
	interval := f.Float64("interval", 1, "seconds between transfers")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 0 || *port == "" || *dir == "" || !devicePattern.MatchString(*device) || (*source != "simulation" && *source != "measured") {
		return errors.New("valid --port, --output, --device-id and --source are required")
	}
	if *count < 1 || *count > 360 || !(*interval >= 0 && *interval <= 60) {
		return errors.New("--count must be 1–360 and --interval must be 0–60 seconds")
	}
	serialPort, err := open(*port)
	if err != nil {
		return err
	}
	defer serialPort.Close()
	return captureLoop(ctx, serialPort, out, *dir, *device, *source, *count, time.Duration(*interval*float64(time.Second)))
}

func RunCapture(ctx context.Context, args []string, out, errlog io.Writer) error {
	return captureArgs(ctx, args, out, errlog, func(path string) (serialPort, error) {
		port, err := serial.Open(path, &serial.Mode{BaudRate: 115200})
		if err != nil {
			return nil, err
		}
		if err := port.SetReadTimeout(100 * time.Millisecond); err != nil {
			_ = port.Close()
			return nil, err
		}
		return port, nil
	})
}
