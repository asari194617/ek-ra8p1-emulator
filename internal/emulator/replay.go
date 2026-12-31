package emulator

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"image"
	"image/png"
	"math"
	"math/big"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"time"
)

var (
	timestampPattern = regexp.MustCompile(`^\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(\.\d{1,6})?(Z|[+-]\d\d:\d\d)$`)
	devicePattern    = regexp.MustCompile(`^[A-Za-z0-9._-]{1,64}$`)
	frameTime        = regexp.MustCompile(`\bpts_time:([\d.eE+-]+)`)
	inputOptions     = []string{"-protocol_whitelist", "file", "-format_whitelist", "mov,matroska,webm"}
)

type frameSource interface {
	Frame(context.Context, int) (Preview, error)
}

type replay struct {
	device      string
	start       time.Time
	calibration calibration
	video       *video
}

func (r replay) Frame(ctx context.Context, index int) (Preview, error) {
	count := 4
	if r.video != nil {
		count = r.video.count
	}
	index, err := resolveFrame(index, count)
	if err != nil {
		return Preview{}, err
	}
	footage := "synthetic"
	var img image.Image
	offset := time.Duration(index) * time.Second
	if r.video == nil {
		img = syntheticFrame(index)
	} else {
		footage = "recording"
		img, offset, err = r.video.frame(ctx, index)
		if err != nil {
			return Preview{}, err
		}
	}
	return preview(img, r.calibration, index, count, footage, Metadata{DeviceID: r.device, Source: "simulation", ObservedAt: r.start.Add(offset).UTC().Format(time.RFC3339Nano)})
}

type video struct {
	path  string
	count int
}

func runMedia(ctx context.Context, tool string, args ...string) ([]byte, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, 15*time.Second)
	defer cancel()
	var log bytes.Buffer
	command := exec.CommandContext(ctx, tool, args...)
	command.Stderr = &log
	out, err := command.Output()
	if err != nil {
		return nil, nil, fmt.Errorf("%s could not read the recording: %w", tool, err)
	}
	return out, log.Bytes(), nil
}

func openVideo(ctx context.Context, path string) (*video, error) {
	path, err := filepath.Abs(path)
	if err != nil {
		return nil, err
	}
	args := []string{"-v", "error", "-select_streams", "v:0", "-show_entries", "stream=duration:format=duration,start_time", "-of", "json"}
	data, _, err := runMedia(ctx, "ffprobe", append(append(args, inputOptions...), path)...)
	if err != nil {
		return nil, err
	}
	var info struct {
		Streams []struct {
			Duration string `json:"duration"`
		} `json:"streams"`
		Format struct {
			Duration string `json:"duration"`
			Start    string `json:"start_time"`
		} `json:"format"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return nil, err
	}
	if len(info.Streams) == 0 {
		return nil, errors.New("recording must contain a video stream")
	}
	length := info.Streams[0].Duration
	if length == "" {
		length = info.Format.Duration
	}
	duration, err := strconv.ParseFloat(length, 64)
	if err != nil || !(duration > 0 && duration <= 3600) {
		return nil, errors.New("recording duration must be greater than 0 and at most 1 hour")
	}
	args = []string{"-v", "error", "-select_streams", "v:0", "-read_intervals", fmt.Sprintf("%.6f%%", max(0, duration-2)), "-show_packets", "-show_entries", "packet=pts_time", "-of", "json"}
	data, _, err = runMedia(ctx, "ffprobe", append(append(args, inputOptions...), path)...)
	if err != nil {
		return nil, err
	}
	count, err := videoFrameCount(data, info.Format.Start)
	if err != nil {
		return nil, err
	}
	return &video{path: path, count: count}, nil
}

func videoFrameCount(data []byte, origin string) (int, error) {
	var info struct {
		Packets []struct {
			Time string `json:"pts_time"`
		} `json:"packets"`
	}
	if err := json.Unmarshal(data, &info); err != nil {
		return 0, err
	}
	start := new(big.Rat)
	if origin != "" {
		if _, ok := start.SetString(origin); !ok {
			return 0, errors.New("invalid recording start timestamp")
		}
	}
	var latest *big.Rat
	for _, packet := range info.Packets {
		t, ok := new(big.Rat).SetString(packet.Time)
		if ok && (latest == nil || t.Cmp(latest) > 0) {
			latest = t
		}
	}
	if latest == nil {
		return 0, errors.New("recording has no video frame timestamps")
	}
	latest.Sub(latest, start)
	if latest.Sign() < 0 {
		return 1, nil
	}
	seconds := new(big.Int).Quo(latest.Num(), latest.Denom())
	if !seconds.IsInt64() || seconds.Int64() > 3600 {
		return 0, errors.New("recording timeline is longer than one hour")
	}
	return int(seconds.Int64()) + 1, nil
}

func (v *video) frame(ctx context.Context, index int) (image.Image, time.Duration, error) {
	args := []string{"-nostdin", "-hide_banner", "-loglevel", "info", "-ss", strconv.Itoa(index), "-copyts", "-start_at_zero"}
	args = append(args, inputOptions...)
	args = append(args, "-i", v.path, "-map", "0:v:0", "-an", "-sn", "-vf", "scale=960:640:force_original_aspect_ratio=decrease,showinfo", "-frames:v", "1", "-threads", "1", "-c:v", "png", "-f", "image2pipe", "pipe:1")
	data, log, err := runMedia(ctx, "ffmpeg", args...)
	if err != nil {
		return nil, 0, err
	}
	match := frameTime.FindSubmatch(log)
	if len(match) == 0 {
		return nil, 0, errors.New("no decodable frame at this position")
	}
	seconds, err := strconv.ParseFloat(string(match[1]), 64)
	if err != nil || math.Abs(seconds) > 3601 || math.IsNaN(seconds) {
		return nil, 0, errors.New("invalid frame timestamp")
	}
	img, err := png.Decode(bytes.NewReader(data))
	return img, time.Duration(math.Round(seconds*1e6)) * time.Microsecond, err
}
