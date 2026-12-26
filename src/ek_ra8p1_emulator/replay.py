"""Recorded video and deterministic synthetic frame sources."""

import base64
import json
import re
import subprocess
from dataclasses import dataclass
from datetime import UTC, datetime, timedelta
from io import BytesIO
from math import floor, isfinite
from pathlib import Path

from PIL import Image

from .roof import Calibration, annotated_frame, estimate, synthetic_frame

TIMESTAMP = re.compile(r"\d{4}-\d\d-\d\dT\d\d:\d\d:\d\d(?:\.\d{1,6})?(?:Z|[+-]\d\d:\d\d)")
DEVICE_ID = re.compile(r"[A-Za-z0-9._-]{1,64}")
FRAME_TIME = re.compile(rb"\bpts_time:([\d.eE+-]+)")
INPUT_OPTIONS = ("-protocol_whitelist", "file", "-format_whitelist", "mov,matroska,webm")


def capture_start(value):
    if not TIMESTAMP.fullmatch(value):
        raise ValueError("capture start must be an RFC3339 timestamp with a UTC offset")
    return datetime.fromisoformat(value).astimezone(UTC)


def run_media(*command):
    try:
        return subprocess.run(
            command, capture_output=True, check=True, timeout=15, stdin=subprocess.DEVNULL
        )
    except (OSError, subprocess.SubprocessError) as error:
        raise ValueError(f"{command[0]} could not read the recording") from error


@dataclass(frozen=True)
class Video:
    path: Path
    frame_count: int

    @classmethod
    def open(cls, path):
        result = run_media(
            "ffprobe",
            "-v",
            "error",
            "-select_streams",
            "v:0",
            "-show_entries",
            "stream=duration:format=duration,start_time",
            "-of",
            "json",
            *INPUT_OPTIONS,
            str(path),
        )
        info = json.loads(result.stdout)
        try:
            stream, *_ = info["streams"]
            duration = float(stream.get("duration") or info["format"]["duration"])
        except (KeyError, TypeError, ValueError) as error:
            raise ValueError(
                "recording must contain a video stream with a known duration"
            ) from error
        if not isfinite(duration) or not 0 < duration <= 3600:
            raise ValueError("recording duration must be greater than 0 and at most 1 hour")
        # A container can end after its final video frame (for example, during
        # audio padding). Limit the timeline to positions with a video frame.
        packets = run_media(
            "ffprobe",
            "-v",
            "error",
            "-select_streams",
            "v:0",
            "-read_intervals",
            f"{max(0, duration - 2):.6f}%",
            "-show_packets",
            "-show_entries",
            "packet=pts_time",
            "-of",
            "json",
            *INPUT_OPTIONS,
            str(path),
        )
        start = float(info["format"].get("start_time", 0))
        timestamps = [
            float(packet["pts_time"]) - start
            for packet in json.loads(packets.stdout).get("packets", [])
            if "pts_time" in packet
        ]
        if not timestamps:
            raise ValueError("recording has no video frame timestamps")
        return cls(path, max(1, floor(max(timestamps)) + 1))

    def frame(self, index):
        result = run_media(
            "ffmpeg",
            "-nostdin",
            "-hide_banner",
            "-loglevel",
            "info",
            "-ss",
            str(index),
            "-copyts",
            "-start_at_zero",
            *INPUT_OPTIONS,
            "-i",
            str(self.path),
            "-map",
            "0:v:0",
            "-an",
            "-sn",
            "-vf",
            "scale=960:640:force_original_aspect_ratio=decrease,showinfo",
            "-frames:v",
            "1",
            "-threads",
            "1",
            "-c:v",
            "png",
            "-f",
            "image2pipe",
            "pipe:1",
        )
        timestamp = FRAME_TIME.search(result.stderr)
        if not result.stdout or timestamp is None:
            raise ValueError("no decodable frame at this position")
        with Image.open(BytesIO(result.stdout)) as image:
            return image.convert("RGB"), float(timestamp[1])


@dataclass(frozen=True)
class Replay:
    device_id: str
    start: datetime
    calibration: Calibration
    video: Video | None = None

    @property
    def frame_count(self):
        return self.video.frame_count if self.video else 4

    def frame(self, index):
        count = self.frame_count
        index = frame_index(index, count)
        image, offset = (
            self.video.frame(index) if self.video else (synthetic_frame(index), index)
        )
        return preview_payload(
            image,
            self.calibration,
            index,
            count,
            {
                "device_id": self.device_id,
                "source": "simulation",
                "footage": "recording" if self.video else "synthetic",
                "observed_at": utc_string(self.start + timedelta(seconds=offset)),
            },
        )


def frame_index(index, count):
    if index == "latest":
        index = count - 1
    if not 0 <= index < count:
        raise IndexError("frame is outside this replay")
    return index


def utc_string(value):
    return value.astimezone(UTC).isoformat().replace("+00:00", "Z")


def preview_payload(image, calibration, index, count, metadata):
    png = BytesIO()
    annotated_frame(image, calibration).save(png, format="PNG")
    return {
        "schema_version": 1,
        **metadata,
        "frame_index": index,
        "frame_count": count,
        "calibration_version": calibration.version,
        "model_version": "bright-neutral-v1",
        "cells": estimate(image, calibration),
        "image_png_base64": base64.b64encode(png.getvalue()).decode("ascii"),
    }
