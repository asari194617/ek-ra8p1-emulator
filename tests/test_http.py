import base64
import json
import os
import subprocess
import sys
from datetime import UTC, datetime
from http.client import HTTPConnection
from io import BytesIO
from threading import Thread

import pytest
from PIL import Image

from ek_ra8p1_emulator.replay import Replay, Video, capture_start
from ek_ra8p1_emulator.roof import DEMO_CALIBRATION
from ek_ra8p1_emulator.server import main, make_server

START = "2026-12-26T06:00:00Z"
ORIGIN = "http://127.0.0.1:3000"


def get(port, path, headers=None):
    connection = HTTPConnection("127.0.0.1", port, timeout=5)
    try:
        connection.request("GET", path, headers=headers or {})
        response = connection.getresponse()
        return response.status, dict(response.getheaders()), json.load(response)
    finally:
        connection.close()


@pytest.fixture
def server():
    replay = Replay("roof-01", capture_start(START), DEMO_CALIBRATION)
    with make_server("127.0.0.1", 0, replay) as http:
        thread = Thread(target=http.serve_forever, daemon=True)
        thread.start()
        try:
            yield http.server_port
        finally:
            http.shutdown()
            thread.join()


def test_preview_is_image_and_metadata_from_the_same_frame(server):
    status, headers, payload = get(server, "/api/v1/preview?frame=2", {"Origin": ORIGIN})
    assert status == 200
    assert headers["Access-Control-Allow-Origin"] == ORIGIN
    assert headers["Cache-Control"] == "no-store"
    assert payload["source"] == "simulation"
    assert payload["footage"] == "synthetic"
    assert payload["device_id"] == "roof-01"
    assert payload["observed_at"] == "2026-12-26T06:00:02Z"
    assert payload["frame_index"] == 2
    assert payload["frame_count"] == 4
    assert len(payload["cells"]) == 9
    assert payload["cells"][-1]["snow_fraction"] is None
    _, _, first = get(server, "/api/v1/preview")
    assert payload["cells"] != first["cells"]
    with Image.open(BytesIO(base64.b64decode(payload["image_png_base64"]))) as image:
        assert image.size == (720, 480)
        assert image.format == "PNG"


@pytest.mark.parametrize(
    ("path", "headers", "status"),
    [
        ("/healthz", {}, 200),
        ("/api/v1/preview?frame=4", {}, 404),
        ("/api/v1/preview?frame=-1", {}, 400),
        ("/api/v1/preview?frame=0&frame=1", {}, 400),
        ("/api/v1/preview?frame=99999", {}, 400),
        ("/api/v1/preview?other=0", {}, 400),
        ("/missing", {}, 404),
        ("/api/v1/preview", {"Origin": "https://external.invalid"}, 403),
        ("/api/v1/preview", {"Host": "external.invalid:8781"}, 403),
    ],
)
def test_request_validation(server, path, headers, status):
    received, _, _ = get(server, path, headers)
    assert received == status


@pytest.mark.parametrize(
    "args",
    [
        ["--origin", "http://127.0.0.1:bad"],
        ["--origin", "https://127.0.0.1:3000"],
        ["--device-id", "invalid id"],
        ["--video", "sample.mp4"],
        ["--roi", "roi.json"],
        ["--capture-start", "2026-12-26T06:00:00"],
        ["--port", "65536"],
    ],
)
def test_invalid_cli_config(args):
    with pytest.raises(SystemExit, match="2"):
        main(args)


def test_normalizes_offset_to_utc():
    assert capture_start("2026-12-26T15:00:00+09:00") == datetime(2026, 12, 26, 6, tzinfo=UTC)


def test_video_replay_over_installed_cli(tmp_path):
    video = tmp_path / "sample.mkv"
    roi = tmp_path / "roi.json"
    roi.write_text(
        json.dumps({"version": "flat", "corners": [[0, 0], [1, 0], [1, 1], [0, 1]]})
    )
    subprocess.run(
        [
            "ffmpeg",
            "-v",
            "error",
            "-f",
            "lavfi",
            "-i",
            "color=c=white:s=320x240:r=30000/1001:d=2",
            "-vf",
            "drawbox=x=0:y=0:w=iw:h=ih:color=steelblue:t=fill:enable='gte(t,0.9)'",
            "-c:v",
            "ffv1",
            str(video),
        ],
        check=True,
        timeout=10,
    )
    executable = os.environ.get("EK_RA8P1_E2E_EXE")
    command = (
        [executable] if executable else [sys.executable, "-m", "ek_ra8p1_emulator.server"]
    )
    with subprocess.Popen(
        [
            *command,
            "--port",
            "0",
            "--device-id",
            "carport-02",
            "--video",
            str(video),
            "--roi",
            str(roi),
            "--capture-start",
            START,
        ],
        stdout=subprocess.PIPE,
        stderr=subprocess.PIPE,
        text=True,
    ) as process:
        try:
            assert process.stdout is not None
            line = process.stdout.readline()
            assert "EK-RA8P1 preview API" in line
            port = int(line.rsplit(":", 1)[1])
            _, _, first = get(port, "/api/v1/preview")
            status, _, second = get(port, "/api/v1/preview?frame=1")
            assert status == 200
            assert second["device_id"] == "carport-02"
            assert second["footage"] == "recording"
            assert second["frame_count"] == 2
            assert second["observed_at"] == "2026-12-26T06:00:01.001000Z"
            assert all(cell["snow_fraction"] == 1 for cell in first["cells"])
            assert all(cell["snow_fraction"] == 0 for cell in second["cells"])
        finally:
            process.terminate()
            process.communicate(timeout=5)


def test_recording_open_and_frame_failures(tmp_path):
    missing = tmp_path / "missing.mkv"
    with pytest.raises(ValueError, match="ffprobe"):
        Video.open(missing)
    replay = Replay("roof-01", capture_start(START), DEMO_CALIBRATION, Video(missing, 1))
    with make_server("127.0.0.1", 0, replay) as http:
        thread = Thread(target=http.handle_request, daemon=True)
        thread.start()
        status, _, _ = get(http.server_port, "/api/v1/preview")
        thread.join(timeout=5)
    assert status == 422
