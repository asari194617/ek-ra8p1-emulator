"""Capture EK-RA8P1 UART frames on a Pi and reopen them through the preview API."""

import argparse
import json
import re
import struct
import tempfile
import time
from dataclasses import dataclass
from datetime import UTC, datetime
from pathlib import Path
from uuid import uuid4
from zlib import crc32

from PIL import Image, PngImagePlugin
from serial import Serial

from .replay import DEVICE_ID, capture_start, frame_index, preview_payload, utc_string
from .roof import Calibration

MAGIC = b"RA8F"
HEADER = struct.Struct("<4s8sHHI")
SIZE = (256, 150)
SESSION_ID = re.compile(r"[0-9a-f]{32}")
SOURCES = ("simulation", "measured")


def read_exact(port, size, deadline):
    data = bytearray()
    while len(data) < size:
        if time.monotonic() >= deadline:
            raise TimeoutError("timed out waiting for the EK-RA8P1 frame")
        data.extend(port.read(size - len(data)))
    return bytes(data)


def take_frame(port, *, timeout=15):
    request_id = uuid4().hex[:8].encode("ascii")
    port.reset_input_buffer()
    port.write(b"F" + request_id + b"\n")
    deadline = time.monotonic() + timeout
    prefix = bytearray()
    while True:
        prefix.extend(read_exact(port, 1, deadline))
        if len(prefix) > len(MAGIC):
            del prefix[0]
        if prefix != MAGIC:
            continue
        _, reply_id, width, height, checksum = HEADER.unpack(
            prefix + read_exact(port, HEADER.size - len(prefix), deadline)
        )
        if reply_id != request_id:
            prefix.clear()
            continue
        if (width, height) != SIZE:
            raise ValueError("unexpected EK-RA8P1 frame dimensions")
        # The board snapshots after receiving the request. Use the Pi's time
        # when the matching header arrives, before the ~6.7 s UART payload.
        observed_at = utc_string(datetime.now(UTC))
        payload = read_exact(port, width * height * 2, deadline)
        if crc32(payload) != checksum:
            raise ValueError("EK-RA8P1 frame checksum mismatch")
        return Image.frombytes("RGB", SIZE, payload, "raw", "BGR;16"), observed_at


def save_capture(directory, index, image, metadata):
    info = PngImagePlugin.PngInfo()
    info.add_itxt("ek_ra8p1", json.dumps(metadata, separators=(",", ":")))
    temp = None
    target = directory / f"{index:04d}.png"
    try:
        with tempfile.NamedTemporaryFile(
            dir=directory, prefix=".capture-", delete=False
        ) as file:
            temp = Path(file.name)
            image.save(file, format="PNG", pnginfo=info)
        temp.replace(target)
    finally:
        if temp is not None:
            temp.unlink(missing_ok=True)
    return target


def read_capture(path):
    # A capture session only contains the small, fixed-resolution PNGs written
    # by the Pi collector. The metadata travels atomically with the image.
    if path.is_symlink():
        raise ValueError("capture must be a regular PNG")
    with Image.open(path, formats=("PNG",)) as image:
        if image.size != SIZE or image.mode != "RGB":
            raise ValueError("invalid capture image")
        metadata = json.loads(image.info.get("ek_ra8p1", "{}"))
        if (
            not isinstance(metadata, dict)
            or not isinstance(metadata.get("device_id"), str)
            or not DEVICE_ID.fullmatch(metadata["device_id"])
            or metadata.get("source") not in SOURCES
            or any(
                not SESSION_ID.fullmatch(str(metadata.get(key, "")))
                for key in ("session_id", "capture_id")
            )
            or not isinstance(metadata.get("observed_at"), str)
        ):
            raise ValueError("invalid capture metadata")
        fields = {
            key: metadata[key] for key in ("device_id", "source", "session_id", "capture_id")
        }
        fields["observed_at"] = utc_string(capture_start(metadata["observed_at"]))
        return image.copy(), fields


@dataclass(frozen=True)
class Captures:
    directory: Path
    calibration: Calibration

    def frame(self, index):
        paths = sorted(self.directory.glob("[0-9][0-9][0-9][0-9].png"))
        index = frame_index(index, len(paths))
        image, metadata = read_capture(paths[index])
        return preview_payload(
            image, self.calibration, index, len(paths), {**metadata, "footage": "capture"}
        )


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--port", required=True, help="J-Link virtual serial device path")
    parser.add_argument(
        "--output", type=Path, required=True, help="new private session directory"
    )
    parser.add_argument("--device-id", required=True)
    parser.add_argument("--source", choices=SOURCES, default="simulation")
    parser.add_argument("--count", type=int, default=1)
    parser.add_argument("--interval", type=float, default=1, help="seconds between transfers")
    args = parser.parse_args(argv)
    if not DEVICE_ID.fullmatch(args.device_id):
        parser.error(
            "--device-id must be 1–64 ASCII letters, digits, dots, underscores or hyphens"
        )
    if not 1 <= args.count <= 360 or not 0 <= args.interval <= 60:
        parser.error("--count must be 1–360 and --interval must be 0–60 seconds")

    session_id = uuid4().hex
    try:
        with Serial(args.port, 115200, timeout=0.1, write_timeout=1, exclusive=True) as port:
            args.output.mkdir(mode=0o700)
            for index in range(args.count):
                if index:
                    time.sleep(args.interval)
                image, observed_at = take_frame(port)
                path = save_capture(
                    args.output,
                    index,
                    image,
                    {
                        "device_id": args.device_id,
                        "source": args.source,
                        "session_id": session_id,
                        "capture_id": uuid4().hex,
                        "observed_at": observed_at,
                    },
                )
                print(path, flush=True)
    except (OSError, ValueError) as error:
        parser.exit(2, f"ek-ra8p1-capture: {error}\n")
    except KeyboardInterrupt:
        return 130
    return 0
