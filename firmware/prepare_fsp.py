"""Create an EK-RA8P1 v1 FSP project from the pinned official MIPI CSI example."""

import argparse
import shutil
import subprocess
from pathlib import Path

UPSTREAM = "52637d95ff4f4011b2708ad3d2b10ef5449a48ac"
EXAMPLE = Path("example_projects/ek_ra8p1/mipi_csi/mipi_csi_ek_ra8p1_ep")
CMAKE = Path("vscode/mipi_csi_ek_ra8p1_ep_cmakebuild")


def prepare(source, output, cmake=False):
    head = subprocess.check_output(
        ["git", "rev-parse", "HEAD"], cwd=source, text=True
    ).strip()
    if head != UPSTREAM:
        raise ValueError(f"expected Renesas ra-fsp-examples at {UPSTREAM}")
    if output.exists():
        raise FileExistsError(output)

    example = source / EXAMPLE / (CMAKE if cmake else "e2studio")
    driver_path = Path("src/mipi_csi_ep.c")
    driver = (example / driver_path).read_text()
    declaration = '#include "mipi_csi_ep.h"'
    completed = "                gp_next_buffer = p_args->p_buffer;"
    if driver.count(declaration) != 1 or driver.count(completed) != 1:
        raise ValueError("unexpected VIN callback in the Renesas sample")
    driver = driver.replace(
        declaration, declaration + "\n\nvoid ek_camera_on_frame(const uint8_t *pixels);"
    ).replace(
        completed, completed + "\n                ek_camera_on_frame(p_args->p_buffer);"
    )

    config_path = Path("configuration.xml")
    config = (example / config_path).read_text()
    dcache = 'id="config.bsp.fsp.dcache" value="config.bsp.fsp.dcache.enabled"'
    if config.count(dcache) != 1:
        raise ValueError("unexpected cache configuration in the Renesas sample")
    # VIN writes SDRAM independently of the CPU. Keep this capture example
    # uncached so a new frame never reads cache lines from a prior DMA cycle.
    config = config.replace(dcache, dcache.replace(".enabled", ".disabled"))

    overlay = Path(__file__).resolve().parent
    shutil.copytree(example, output, ignore=shutil.ignore_patterns("*.hex", "*.elf"))
    (output / driver_path).write_text(driver)
    (output / config_path).write_text(config)
    shutil.copyfile(overlay / "renesas_capture_app.c", output / "src/mipi_csi_example_app.c")
    for name in ("frame_wire.h", "frame_wire.c"):
        shutil.copyfile(overlay / name, output / "src" / name)
    if cmake:
        # FSP regenerates its explicit source list from configuration.xml.
        # Declare the added file in the project's durable CMake entry point.
        with (output / "CMakeLists.txt").open("a") as build:
            build.write("\ntarget_sources(${PROJECT_NAME}.elf PRIVATE src/frame_wire.c)\n")


if __name__ == "__main__":
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("renesas_examples", type=Path)
    parser.add_argument("output", type=Path)
    parser.add_argument("--cmake", action="store_true", help="use the VS Code CMake project")
    args = parser.parse_args()
    try:
        prepare(args.renesas_examples, args.output, cmake=args.cmake)
    except (OSError, ValueError, subprocess.CalledProcessError) as error:
        parser.exit(2, f"{error}\n")
