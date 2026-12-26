import base64
import json
import os
import pty
import select
import subprocess
from datetime import UTC, datetime
from http.client import HTTPConnection
from io import BytesIO
from pathlib import Path
from threading import Thread

import pytest
from PIL import Image

from ek_ra8p1_emulator.capture import (
    HEADER,
    Captures,
    main,
    read_capture,
    save_capture,
    take_frame,
)
from ek_ra8p1_emulator.roof import Calibration
from ek_ra8p1_emulator.server import make_server

ROOT = Path(__file__).resolve().parents[1]
START = "2026-12-26T06:00:00Z"
CALIBRATION = Calibration.from_json(
    {"version": "fixture-roof", "corners": [[0, 0], [1, 0], [1, 1], [0, 1]]}
)


@pytest.fixture(scope="module")
def firmware_fixture(tmp_path_factory):
    target = tmp_path_factory.mktemp("firmware") / "board-fixture"
    subprocess.run(
        [
            "cc",
            "-std=c11",
            "-Wall",
            "-Wextra",
            "-Werror",
            "-I",
            str(ROOT / "firmware"),
            str(ROOT / "firmware/frame_wire.c"),
            str(ROOT / "tests/board_fixture.c"),
            "-o",
            str(target),
        ],
        check=True,
    )
    return target


def capture_from_pty(firmware_fixture, tmp_path, *, corrupt=False):
    master, slave = pty.openpty()
    failures = []

    def simulated_board():
        try:
            for _ in range(1 if corrupt else 2):
                command = bytearray()
                while not command.endswith(b"\n"):
                    assert select.select([master], [], [], 5)[0]
                    command.extend(os.read(master, 1))
                assert command[:1] == b"F" and len(command) == 10
                token = command[1:9].decode("ascii")
                frame = subprocess.check_output([firmware_fixture, token], timeout=5)
                assert len(frame) == HEADER.size + 256 * 150 * 2
                old_token = b"00000000" if token != "00000000" else b"11111111"
                os.write(master, b"RA8P1 boot log\r\nRA8F" + old_token + frame[12:20])
                if corrupt:
                    frame = frame[:-1] + bytes((frame[-1] ^ 1,))
                for offset in range(0, len(frame), 512):
                    assert os.write(master, frame[offset : offset + 512]) == len(
                        frame[offset : offset + 512]
                    )
        except (OSError, AssertionError, subprocess.SubprocessError) as error:
            failures.append(error)

    output = tmp_path / "session"
    thread = Thread(target=simulated_board, daemon=True)
    thread.start()
    try:
        result = main(
            [
                "--port",
                os.ttyname(slave),
                "--output",
                str(output),
                "--source",
                "measured",
                "--device-id",
                "carport-01",
                "--count",
                "1" if corrupt else "2",
                "--interval",
                "0",
            ]
        )
    finally:
        thread.join(timeout=6)
        os.close(slave)
        os.close(master)
    assert not thread.is_alive()
    assert not failures
    return result, output


def test_c_firmware_frames_reach_the_preview_api_over_a_pseudo_serial_port(
    firmware_fixture, tmp_path
):
    before = datetime.now(UTC)
    result, directory = capture_from_pty(firmware_fixture, tmp_path)
    assert result == 0
    assert directory.stat().st_mode & 0o777 == 0o700
    first, metadata = read_capture(directory / "0000.png")
    assert first.getpixel((0, 0)) == (255, 0, 0)
    assert first.getpixel((40, 10)) == (255, 255, 255)
    timestamp = datetime.fromisoformat(metadata["observed_at"])
    assert before <= timestamp <= datetime.now(UTC)
    assert (directory / "0000.png").stat().st_mode & 0o777 == 0o600

    replay = Captures(directory, CALIBRATION)
    with make_server("127.0.0.1", 0, replay) as server:
        thread = Thread(target=server.handle_request, daemon=True)
        thread.start()
        port = HTTPConnection("127.0.0.1", server.server_port, timeout=5)
        try:
            port.request("GET", "/api/v1/preview?frame=latest")
            response = port.getresponse()
            assert response.status == 200
            frame = json.load(response)
        finally:
            port.close()
            thread.join(timeout=5)
    assert frame["frame_index"] == 1
    assert frame["frame_count"] == 2
    assert frame["footage"] == "capture"
    assert frame["source"] == "measured"
    assert frame["device_id"] == "carport-01"
    assert frame["session_id"] == metadata["session_id"]
    assert frame["capture_id"] != metadata["capture_id"]
    assert datetime.fromisoformat(frame["observed_at"]) >= timestamp
    assert frame["cells"][0]["snow_fraction"] > 0.8
    assert frame["cells"][-1]["snow_fraction"] is None
    with Image.open(BytesIO(base64.b64decode(frame["image_png_base64"]))) as image:
        assert image.size == (256, 150)
        assert "ek_ra8p1" not in image.info


def test_corrupted_frame_is_never_saved(firmware_fixture, tmp_path, capsys):
    with pytest.raises(SystemExit, match="2"):
        capture_from_pty(firmware_fixture, tmp_path, corrupt=True)
    assert "checksum mismatch" in capsys.readouterr().err
    assert not list((tmp_path / "session").iterdir())


def test_read_captures_as_they_arrive_and_reject_invalid_inputs(tmp_path):
    directory = Captures(tmp_path, CALIBRATION)
    with pytest.raises(IndexError):
        directory.frame("latest")
    image = Image.new("RGB", (256, 150), "white")
    metadata = {
        "device_id": "carport-01",
        "source": "simulation",
        "observed_at": START,
        "session_id": "a" * 32,
        "capture_id": "b" * 32,
    }
    save_capture(tmp_path, 0, image, metadata)
    assert directory.frame("latest")["frame_index"] == 0
    save_capture(tmp_path, 1, image, {**metadata, "capture_id": "c" * 32})
    assert directory.frame("latest")["frame_index"] == 1
    save_capture(tmp_path, 2, image, {**metadata, "source": "invalid"})
    with pytest.raises(ValueError, match="invalid capture metadata"):
        directory.frame("latest")
    save_capture(tmp_path, 3, Image.new("RGB", (1, 1)), metadata)
    with pytest.raises(ValueError, match="invalid capture image"):
        directory.frame("latest")
    (tmp_path / "0004.png").symlink_to(tmp_path / "0000.png")
    with pytest.raises(ValueError, match="regular PNG"):
        directory.frame("latest")


def test_serial_timeout_aborts_capture():
    class EmptyPort:
        reset_input_buffer = staticmethod(lambda: None)
        write = staticmethod(lambda _: None)
        read = staticmethod(lambda _: b"")

    with pytest.raises(TimeoutError):
        take_frame(EmptyPort(), timeout=0)


@pytest.mark.parametrize("arguments", [["--count", "0"], ["--device-id", "bad id"]])
def test_capture_rejects_invalid_cli_config(tmp_path, arguments):
    with pytest.raises(SystemExit, match="2"):
        main(
            [
                "--port",
                "/dev/null",
                "--output",
                str(tmp_path),
                "--device-id",
                "test",
                *arguments,
            ]
        )
