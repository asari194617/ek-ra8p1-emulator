"""Rectify the calibrated roof plane and estimate snow coverage per visible cell."""

from dataclasses import dataclass

from PIL import Image, ImageDraw

SIZE = 270
CELL_SIZE = SIZE // 3
MIN_VALID_FRACTION = 0.5


@dataclass(frozen=True)
class Calibration:
    version: str
    # Image coordinates in clockwise order from the house-side left corner.
    corners: tuple[tuple[float, float], ...]
    excluded: frozenset[tuple[int, int]]

    @classmethod
    def from_json(cls, value):
        if not isinstance(value, dict):
            raise ValueError("calibration must be an object")
        version = value.get("version")
        raw_corners = value.get("corners")
        if not isinstance(version, str) or not version.strip() or len(version) > 64:
            raise ValueError("calibration version must be 1–64 characters")
        if not isinstance(raw_corners, list) or len(raw_corners) != 4:
            raise ValueError("calibration needs four corners")
        corners = []
        for point in raw_corners:
            if (
                not isinstance(point, list)
                or len(point) != 2
                or any(type(axis) not in (int, float) or not 0 <= axis <= 1 for axis in point)
            ):
                raise ValueError("corner coordinates must be normalized to 0–1")
            corners.append(tuple(point))
        for i in range(4):
            ax, ay = corners[i]
            bx, by = corners[(i + 1) % 4]
            cx, cy = corners[(i + 2) % 4]
            if (bx - ax) * (cy - by) - (by - ay) * (cx - bx) <= 1e-5:
                raise ValueError("corners must form a clockwise convex quadrilateral")
        raw_excluded = value.get("excluded_cells", [])
        if not isinstance(raw_excluded, list):
            raise ValueError("excluded_cells must be an array")
        excluded = set()
        for cell in raw_excluded:
            if (
                not isinstance(cell, list)
                or len(cell) != 2
                or any(type(index) is not int or not 1 <= index <= 3 for index in cell)
            ):
                raise ValueError("excluded cells must be [row, column], each 1–3")
            excluded.add(tuple(cell))
        return cls(version, tuple(corners), frozenset(excluded))

    def points(self, size):
        width, height = size
        return [(x * width, y * height) for x, y in self.corners]


def perspective(points):
    """Map output pixels on the square to the four input corners."""
    (x0, y0), (x1, y1), (x2, y2), (x3, y3) = points
    dx1, dy1 = x1 - x2, y1 - y2
    dx2, dy2 = x3 - x2, y3 - y2
    sx, sy = x0 - x1 + x2 - x3, y0 - y1 + y2 - y3
    determinant = dx1 * dy2 - dx2 * dy1
    g = (sx * dy2 - dx2 * sy) / determinant
    h = (dx1 * sy - sx * dy1) / determinant
    return (
        (x1 - x0 + g * x1) / SIZE,
        (x3 - x0 + h * x3) / SIZE,
        x0,
        (y1 - y0 + g * y1) / SIZE,
        (y3 - y0 + h * y3) / SIZE,
        y0,
        g / SIZE,
        h / SIZE,
    )


def estimate(image, calibration):
    rectified = image.transform(
        (SIZE, SIZE),
        Image.Transform.PERSPECTIVE,
        perspective(calibration.points(image.size)),
        resample=Image.Resampling.BILINEAR,
    )
    cells = []
    for row in range(3):
        for column in range(3):
            key = (row + 1, column + 1)
            valid = snow = 0
            if key not in calibration.excluded:
                x, y = column * CELL_SIZE, row * CELL_SIZE
                region = rectified.crop((x, y, x + CELL_SIZE, y + CELL_SIZE))
                for pixel in region.get_flattened_data():
                    darkest, brightest = min(pixel), max(pixel)
                    if brightest >= 35:
                        valid += 1
                        snow += darkest >= 180 and brightest - darkest <= 45
            valid_fraction = valid / (CELL_SIZE**2)
            cells.append(
                {
                    "row": key[0],
                    "column": key[1],
                    "valid_fraction": round(valid_fraction, 4),
                    "snow_fraction": (
                        round(snow / valid, 4)
                        if valid_fraction >= MIN_VALID_FRACTION
                        else None
                    ),
                }
            )
    return cells


DEMO_CALIBRATION = Calibration.from_json(
    {
        "version": "synthetic-roof-v1",
        "corners": [[0.25, 0.27], [0.75, 0.27], [0.91, 0.83], [0.09, 0.83]],
        "excluded_cells": [[3, 3]],
    }
)


def synthetic_frame(index):
    image = Image.new("RGB", (720, 480), "#bac9d4")
    draw = ImageDraw.Draw(image)
    draw.rectangle((0, 242, 720, 480), fill="#63777a")
    draw.rectangle((35, 78, 235, 314), fill="#7f8c85")
    draw.polygon([(30, 84), (130, 28), (245, 84)], fill="#3e515e")
    draw.rectangle((55, 104, 111, 172), fill="#d2dfdf", outline="#465965", width=4)
    draw.rectangle((147, 103, 211, 172), fill="#d2dfdf", outline="#465965", width=4)
    draw.rectangle((119, 312, 138, 431), fill="#445663")
    draw.rectangle((574, 312, 594, 431), fill="#445663")
    points = DEMO_CALIBRATION.points(image.size)
    a, b, c, d, e, f, g, h = perspective(points)

    def project(x, y):
        scale = g * x + h * y + 1
        return ((a * x + b * y + c) / scale, (d * x + e * y + f) / scale)

    draw.polygon(points, fill="#4e6d82")
    for pos in range(15, SIZE, 15):
        draw.line((project(pos, 0), project(pos, SIZE)), fill="#59788b", width=1)
    for polygon in (
        [(0, 0), (158, 0), (147, 42), (108, 72), (48, 61), (0, 85)],
        [(0, 95), (55, 91), (92, 109), (87, 159), (51, 209), (0, 198)],
        [(99, 181), (180, 149), (216, 163), (201, 204), (155, 223), (114, 215)],
    ):
        draw.polygon(
            [project(min(SIZE, x + index * 7), y) for x, y in polygon],
            fill="#e8f0f4",
        )
    draw.polygon(
        [project(x, y) for x, y in [(180, 180), (270, 180), (270, 270), (180, 270)]],
        fill="#15222a",
    )
    return image


def annotated_frame(image, calibration):
    marked = image.copy()
    points = calibration.points(image.size)
    ImageDraw.Draw(marked).line([*points, points[0]], fill="#42d5c3", width=3)
    return marked
