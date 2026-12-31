# EK-RA8P1 Emulator

Run reproducible EK-RA8P1 camera workloads on a development machine or in CI. Replay synthetic scenes, local recordings, or frames captured over the evaluation kit's debug UART. The HTTP preview returns the image, device ID, observation time, and input type together.

The emulator covers the camera data path and its frame transport. See the [hardware coverage table](docs/ek-ra8p1-coverage.md) for the scope of the model.

## Get started

```sh
go run ./cmd/ek-ra8p1-emulator
```

Or run `docker compose up --build --wait`. Both serve the preview at `http://127.0.0.1:8781`. Set `EK_RA8P1_PORT` to change the host port for Docker. The [`--origin`](#http-api) flag controls which local browser origin can read the API.

```sh
curl --fail http://127.0.0.1:8781/healthz
curl --fail 'http://127.0.0.1:8781/api/v1/preview?frame=latest' |
  jq '{device_id, observed_at, footage, frame_index, frame_count, cells}'
```

## Input sources

- **Synthetic** is the default and includes four deterministic frames. Set `--capture-start` to an RFC3339 timestamp to make the observation times deterministic as well.
- **Recording** takes `--video`, `--roi`, and `--capture-start`. Install FFmpeg and ffprobe for MP4, MOV, MKV, and WebM files up to one hour. Requests seek in one-second increments and use the decoded frame's presentation timestamp.
- **UART capture** takes a `--captures` session directory and `--roi`. The capture tool writes frames and metadata atomically. See the [capture and firmware guide](docs/pi-camera-capture.md).

```sh
go run ./cmd/ek-ra8p1-emulator \
  --video recordings/sample.mp4 --roi recordings/roi.json \
  --device-id camera-01 --capture-start 2026-12-26T06:00:00Z
```

The calibration file defines a clockwise quadrilateral from its upper-left corner. Coordinates are normalized from 0 to 1 in the displayed image. Optional excluded cells use 1-based row and column coordinates.

```json
{
  "version": "example-v1",
  "corners": [[0.25, 0.27], [0.75, 0.27], [0.91, 0.83], [0.09, 0.83]],
  "excluded_cells": [[3, 3]]
}
```

## HTTP API

| Path | Response |
| --- | --- |
| `GET /healthz` | `{"status":"ok"}` |
| `GET /api/v1/preview?frame=0` | Versioned JSON with timestamps, source metadata, a base64 PNG, and a calibrated 3×3 grid |

`frame` accepts a zero-based index or `latest`. The default is the first frame. Preview cells include valid-pixel fraction and a simple bright-neutral snow estimate for the sample scene. The estimate is `null` where fewer than half the pixels are valid. Treat it as an example image-processing output when working with new scenes.

The default browser origin is `http://127.0.0.1:3000`. Use `--origin http://localhost:3000` or another loopback HTTP origin when needed. The service checks the Host and Origin headers, and Compose binds to loopback by default.

## CI and development

Install Go 1.25 or newer, FFmpeg, and a C compiler. Unit and integration suites each require at least 80% Go statement coverage for the emulator implementation. The integration suite uses HTTP, FFmpeg, and the C firmware's frame serializer. CI also checks the Compose launch and cross-compiles the frame encoder for Cortex-M85.

```sh
gofmt -l cmd internal
go vet ./...
for suite in Unit Integration; do
  go test -race -run "^Test$suite" -coverprofile "coverage-$suite.out" ./internal/...
  ./scripts/check-coverage.sh "coverage-$suite.out"
done
```

See [Contributing](CONTRIBUTING.md), [Security](SECURITY.md), and the [MIT license](LICENSE).
