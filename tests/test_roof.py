import pytest
from PIL import Image, ImageDraw

from ek_ra8p1_emulator.roof import Calibration, estimate

CORNERS = [[0, 0], [1, 0], [1, 1], [0, 1]]


@pytest.mark.parametrize(
    "value",
    [
        [],
        {"version": ""},
        {"version": "test", "corners": CORNERS[:3]},
        {"version": "test", "corners": [[-1, 0], *CORNERS[1:]]},
        {"version": "test", "corners": [[True, 0], *CORNERS[1:]]},
        {"version": "test", "corners": CORNERS[::-1]},
        {"version": "test", "corners": [*CORNERS[:2], CORNERS[3], CORNERS[2]]},
        {"version": "test", "corners": CORNERS, "excluded_cells": [[4, 2]]},
        {"version": "test", "corners": CORNERS, "excluded_cells": None},
    ],
)
def test_reject_invalid_calibration(value):
    with pytest.raises(ValueError):
        Calibration.from_json(value)


def test_snow_coverage_uses_only_valid_pixels_and_keeps_unknown_cells():
    calibration = Calibration.from_json(
        {"version": "test", "corners": CORNERS, "excluded_cells": [[3, 3]]}
    )
    image = Image.new("RGB", (270, 270), "#476b90")
    draw = ImageDraw.Draw(image)
    draw.rectangle((0, 0, 44, 89), fill="#eeeeee")
    draw.rectangle((45, 0, 59, 89), fill="#000000")
    draw.rectangle((0, 90, 89, 179), fill="#000000")
    draw.rectangle((180, 180, 269, 269), fill="#ffffff")
    cells = estimate(image, calibration)

    assert [(cell["row"], cell["column"]) for cell in cells] == [
        (row, column) for row in range(1, 4) for column in range(1, 4)
    ]
    assert cells[0]["snow_fraction"] == 0.6
    assert cells[0]["valid_fraction"] == 0.8333
    assert cells[1]["snow_fraction"] == 0
    assert cells[3]["snow_fraction"] is None
    assert cells[8]["snow_fraction"] is None
    assert cells[8]["valid_fraction"] == 0


def test_perspective_grid_reads_roof_pixels_in_house_to_road_order():
    calibration = Calibration.from_json(
        {"version": "test", "corners": [[0.3, 0.1], [0.7, 0.1], [0.9, 0.9], [0.1, 0.9]]}
    )
    image = Image.new("RGB", (500, 500), "#4f6473")
    ImageDraw.Draw(image).rectangle((0, 0, 249, 150), fill="white")
    cells = estimate(image, calibration)
    assert cells[0]["snow_fraction"] > 0.95
    assert 0.45 < cells[1]["snow_fraction"] < 0.55
    assert cells[2]["snow_fraction"] == 0
    assert cells[6]["snow_fraction"] == 0
