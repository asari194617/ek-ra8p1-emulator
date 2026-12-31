package emulator

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"time"
)

const defaultOrigin = "http://127.0.0.1:3000"

func localFrontend(origin string) bool {
	u, err := url.Parse(origin)
	if err != nil || u.Scheme != "http" {
		return false
	}
	host := u.Hostname()
	port, err := strconv.Atoi(u.Port())
	return err == nil && port >= 0 && port <= 65535 && (host == "127.0.0.1" || host == "localhost") && origin == "http://"+host+":"+u.Port()
}

func newHandler(source frameSource, origin string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("Vary", "Origin")
		requestOrigin := r.Header.Get("Origin")
		if requestOrigin == origin {
			w.Header().Set("Access-Control-Allow-Origin", origin)
		}
		reply := func(status int, val any) { w.WriteHeader(status); _ = json.NewEncoder(w).Encode(val) }
		fail := func(status int, reason string) { reply(status, map[string]string{"error": reason}) }
		if !localFrontend("http://"+r.Host) || (requestOrigin != "" && requestOrigin != origin) {
			fail(http.StatusForbidden, "local access only")
			return
		}
		if r.Method != http.MethodGet {
			w.Header().Set("Allow", "GET")
			fail(http.StatusMethodNotAllowed, "GET required")
			return
		}
		switch r.URL.Path {
		case "/healthz":
			reply(http.StatusOK, map[string]string{"status": "ok"})
		case "/api/v1/preview":
			index, err := parseIndex(r.URL.RawQuery)
			if err != nil {
				fail(http.StatusBadRequest, err.Error())
				return
			}
			value, err := source.Frame(r.Context(), index)
			switch {
			case errors.Is(err, errFrameRange):
				fail(http.StatusNotFound, err.Error())
			case err != nil:
				fail(http.StatusUnprocessableEntity, "unable to decode frame")
			default:
				reply(http.StatusOK, value)
			}
		default:
			fail(http.StatusNotFound, "unknown endpoint")
		}
	})
}

func parseIndex(raw string) (int, error) {
	invalid := errors.New("expected a frame index or latest")
	if raw == "" {
		return 0, nil
	}
	fields, err := url.ParseQuery(raw)
	frames := fields["frame"]
	if err != nil || len(fields) != 1 || len(frames) != 1 {
		return 0, invalid
	}
	value := frames[0]
	if value == "latest" {
		return -1, nil
	}
	if value == "" || len(value) > 4 {
		return 0, invalid
	}
	for _, digit := range value {
		if digit < '0' || digit > '9' {
			return 0, invalid
		}
	}
	return strconv.Atoi(value)
}

type options struct {
	host, origin, device, start, video, captures, roi string
	port                                              int
}

func previewOptions(args []string, errlog io.Writer) (options, error) {
	var o options
	f := flag.NewFlagSet("ek-ra8p1-emulator", flag.ContinueOnError)
	f.SetOutput(errlog)
	f.StringVar(&o.host, "host", "127.0.0.1", "loopback host, or 0.0.0.0 inside a container")
	f.IntVar(&o.port, "port", 8781, "HTTP listen port")
	f.StringVar(&o.origin, "origin", defaultOrigin, "allowed HTTP loopback origin")
	f.StringVar(&o.device, "device-id", "", "device ID (default roof-01)")
	f.StringVar(&o.start, "capture-start", "", "RFC3339 capture start time")
	f.StringVar(&o.video, "video", "", "recorded video file")
	f.StringVar(&o.captures, "captures", "", "captured PNG session directory")
	f.StringVar(&o.roi, "roi", "", "JSON calibration file")
	if err := f.Parse(args); err != nil {
		return o, err
	}
	switch {
	case f.NArg() != 0:
		return o, errors.New("unexpected positional arguments")
	case o.host != "127.0.0.1" && o.host != "0.0.0.0":
		return o, errors.New("invalid listen host")
	case o.port < 0 || o.port > 65535:
		return o, errors.New("--port must be between 0 and 65535")
	case !localFrontend(o.origin):
		return o, errors.New("--origin must be an HTTP loopback origin with a port")
	case o.device != "" && !devicePattern.MatchString(o.device):
		return o, errors.New("invalid device ID")
	case o.video != "" && (o.captures != "" || o.roi == "" || o.start == ""):
		return o, errors.New("--video requires --roi and --capture-start and excludes --captures")
	case o.captures != "" && (o.roi == "" || o.device != "" || o.start != ""):
		return o, errors.New("--captures requires --roi and reads timestamps and device IDs from files")
	case o.roi != "" && o.video == "" && o.captures == "":
		return o, errors.New("--roi requires --video or --captures")
	}
	return o, nil
}

func (o options) source(ctx context.Context) (frameSource, error) {
	c, err := readCalibration(o.roi)
	if err != nil {
		return nil, err
	}
	if o.captures != "" {
		info, err := os.Stat(o.captures)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, errors.New("--captures requires an existing directory")
		}
		return captures{o.captures, c}, nil
	}
	start := time.Now().UTC()
	if o.start != "" {
		start, err = normalizeTime(o.start)
		if err != nil {
			return nil, err
		}
	}
	r := replay{device: o.device, start: start, calibration: c}
	if r.device == "" {
		r.device = "roof-01"
	}
	if o.video != "" {
		r.video, err = openVideo(ctx, o.video)
		if err != nil {
			return nil, err
		}
	}
	return r, nil
}

func RunPreview(ctx context.Context, args []string, out, errlog io.Writer) error {
	o, err := previewOptions(args, errlog)
	if err != nil {
		return err
	}
	source, err := o.source(ctx)
	if err != nil {
		return err
	}
	listener, err := net.Listen("tcp", net.JoinHostPort(o.host, strconv.Itoa(o.port)))
	if err != nil {
		return err
	}
	server := &http.Server{Handler: newHandler(source, o.origin), ReadHeaderTimeout: 5 * time.Second, WriteTimeout: 20 * time.Second}
	stop := context.AfterFunc(ctx, func() { _ = server.Close() })
	defer stop()
	fmt.Fprintf(out, "EK-RA8P1 preview API on http://%s\n", listener.Addr())
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}
