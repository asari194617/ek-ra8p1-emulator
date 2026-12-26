"""Serve the replay API to the local Yukimiru development server."""

import argparse
import json
from datetime import UTC, datetime
from functools import partial
from http import HTTPStatus
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
from pathlib import Path
from urllib.parse import parse_qs, urlsplit

from .capture import Captures
from .replay import DEVICE_ID, Replay, Video, capture_start
from .roof import DEMO_CALIBRATION, Calibration

DEFAULT_ORIGIN = "http://127.0.0.1:3000"


def local_frontend(origin):
    try:
        url = urlsplit(origin)
        return (
            url.scheme == "http"
            and url.hostname in {"127.0.0.1", "localhost"}
            and url.port is not None
            and origin == f"http://{url.hostname}:{url.port}"
        )
    except ValueError:
        return False


class Handler(BaseHTTPRequestHandler):
    def __init__(self, *args, replay, origin):
        self.replay = replay
        self.origin = origin
        super().__init__(*args)

    def reply(self, status, value):
        body = json.dumps(value, allow_nan=False).encode()
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.send_header("Content-Length", str(len(body)))
        self.send_header("Cache-Control", "no-store")
        self.send_header("X-Content-Type-Options", "nosniff")
        self.send_header("Vary", "Origin")
        if self.headers.get("Origin") == self.origin:
            self.send_header("Access-Control-Allow-Origin", self.origin)
        self.end_headers()
        self.wfile.write(body)

    def do_GET(self):
        host = self.headers.get("Host", "")
        origin = self.headers.get("Origin")
        if not local_frontend(f"http://{host}") or origin not in (None, self.origin):
            self.reply(HTTPStatus.FORBIDDEN, {"error": "local access only"})
            return
        url = urlsplit(self.path)
        if url.path == "/healthz":
            self.reply(HTTPStatus.OK, {"status": "ok"})
            return
        if url.path != "/api/v1/preview":
            self.reply(HTTPStatus.NOT_FOUND, {"error": "unknown endpoint"})
            return
        try:
            query = parse_qs(url.query, keep_blank_values=True, max_num_fields=1)
            (index,) = query.get("frame", ["0"])
            if set(query) - {"frame"}:
                raise ValueError
            if index != "latest":
                if len(index) > 4 or not index.isascii() or not index.isdecimal():
                    raise ValueError
                index = int(index)
        except ValueError:
            self.reply(HTTPStatus.BAD_REQUEST, {"error": "expected a frame index or latest"})
            return
        try:
            value = self.replay.frame(index)
        except IndexError as error:
            self.reply(HTTPStatus.NOT_FOUND, {"error": str(error)})
        except (OSError, ValueError):
            self.reply(HTTPStatus.UNPROCESSABLE_ENTITY, {"error": "unable to decode frame"})
        else:
            self.reply(HTTPStatus.OK, value)


def make_server(host, port, replay, origin=DEFAULT_ORIGIN):
    return ThreadingHTTPServer((host, port), partial(Handler, replay=replay, origin=origin))


def main(argv=None):
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--host", choices=("127.0.0.1", "0.0.0.0"), default="127.0.0.1")
    parser.add_argument("--port", type=int, default=8781)
    parser.add_argument("--origin", default=DEFAULT_ORIGIN)
    parser.add_argument("--device-id")
    parser.add_argument("--capture-start")
    input_source = parser.add_mutually_exclusive_group()
    input_source.add_argument("--video", type=Path)
    input_source.add_argument("--captures", type=Path)
    parser.add_argument("--roi", type=Path)
    args = parser.parse_args(argv)
    if not local_frontend(args.origin):
        parser.error("--origin must be an HTTP loopback origin with a port")
    if args.device_id is not None and not DEVICE_ID.fullmatch(args.device_id):
        parser.error(
            "--device-id must be 1–64 ASCII letters, digits, dots, underscores or hyphens"
        )
    if args.video and (not args.roi or not args.capture_start):
        parser.error("--video requires --roi and --capture-start")
    if args.captures and (not args.roi or args.capture_start or args.device_id is not None):
        parser.error(
            "--captures requires --roi and reads timestamps and device IDs from files"
        )
    if args.roi and not (args.video or args.captures):
        parser.error("--roi requires --video or --captures")
    if not 0 <= args.port <= 65535:
        parser.error("--port must be between 0 and 65535")
    try:
        start = capture_start(args.capture_start) if args.capture_start else datetime.now(UTC)
        calibration = (
            Calibration.from_json(json.loads(args.roi.read_text()))
            if args.roi
            else DEMO_CALIBRATION
        )
        if args.captures:
            if not args.captures.is_dir():
                raise ValueError("--captures must be an existing capture session directory")
            replay = Captures(args.captures, calibration)
        else:
            replay = Replay(
                args.device_id or "roof-01",
                start,
                calibration,
                Video.open(args.video.resolve()) if args.video else None,
            )
        with make_server(args.host, args.port, replay, args.origin) as server:
            print(
                f"EK-RA8P1 preview API on http://{args.host}:{server.server_port}", flush=True
            )
            server.serve_forever()
    except (OSError, ValueError) as error:
        parser.exit(2, f"ek-ra8p1-emulator: {error}\n")
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    main()
