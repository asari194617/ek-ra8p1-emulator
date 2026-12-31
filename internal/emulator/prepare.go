package emulator

import (
	"errors"
	"flag"
	"fmt"
	"io"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

const FSPRevision = "52637d95ff4f4011b2708ad3d2b10ef5449a48ac"

func replaceOnce(text, needle, replacement string) (string, error) {
	if strings.Count(text, needle) != 1 {
		return "", fmt.Errorf("unexpected FSP template for %q", needle)
	}
	return strings.Replace(text, needle, replacement, 1), nil
}

func prepare(source, output, overlay string, cmake bool) error {
	git := exec.Command("git", "rev-parse", "HEAD")
	git.Dir = source
	head, err := git.Output()
	if err != nil {
		return err
	}
	if strings.TrimSpace(string(head)) != FSPRevision {
		return fmt.Errorf("expected Renesas ra-fsp-examples at %s", FSPRevision)
	}
	return prepareFiles(source, output, overlay, cmake)
}

func prepareFiles(source, output, overlay string, cmake bool) (err error) {
	example := filepath.Join(source, "example_projects/ek_ra8p1/mipi_csi/mipi_csi_ek_ra8p1_ep/e2studio")
	if cmake {
		example = filepath.Join(filepath.Dir(example), "vscode/mipi_csi_ek_ra8p1_ep_cmakebuild")
	}
	driverPath := "src/mipi_csi_ep.c"
	driver, err := os.ReadFile(filepath.Join(example, driverPath))
	if err != nil {
		return err
	}
	const declaration = `#include "mipi_csi_ep.h"`
	patched, err := replaceOnce(string(driver), declaration, declaration+"\n\nvoid ek_camera_on_frame(const uint8_t *pixels);")
	if err != nil {
		return err
	}
	const completed = "                gp_next_buffer = p_args->p_buffer;"
	patched, err = replaceOnce(patched, completed, completed+"\n                ek_camera_on_frame(p_args->p_buffer);")
	if err != nil {
		return err
	}
	config, err := os.ReadFile(filepath.Join(example, "configuration.xml"))
	if err != nil {
		return err
	}
	const cache = `id="config.bsp.fsp.dcache" value="config.bsp.fsp.dcache.enabled"`
	settings, err := replaceOnce(string(config), cache, strings.Replace(cache, ".enabled", ".disabled", 1))
	if err != nil {
		return err
	}
	if err = os.Mkdir(output, 0755); err != nil {
		return err
	}
	defer func() {
		if err != nil {
			_ = os.RemoveAll(output)
		}
	}()
	err = fs.WalkDir(os.DirFS(example), ".", func(name string, item fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if name == "." {
			return nil
		}
		target := filepath.Join(output, filepath.FromSlash(name))
		if item.IsDir() {
			return os.Mkdir(target, 0755)
		}
		suffix := filepath.Ext(name)
		if suffix == ".hex" || suffix == ".elf" {
			return nil
		}
		if !item.Type().IsRegular() {
			return fmt.Errorf("unexpected FSP template entry %s", name)
		}
		info, err := item.Info()
		if err != nil {
			return err
		}
		var data []byte
		switch name {
		case driverPath:
			data = []byte(patched)
		case "configuration.xml":
			data = []byte(settings)
		default:
			data, err = os.ReadFile(filepath.Join(example, filepath.FromSlash(name)))
			if err != nil {
				return err
			}
		}
		if cmake && name == "CMakeLists.txt" {
			data = append(data, "\ntarget_sources(${PROJECT_NAME}.elf PRIVATE src/frame_wire.c)\n"...)
		}
		return os.WriteFile(target, data, info.Mode().Perm())
	})
	if err != nil {
		return err
	}
	for _, file := range [][2]string{{"renesas_capture_app.c", "mipi_csi_example_app.c"}, {"frame_wire.c", "frame_wire.c"}, {"frame_wire.h", "frame_wire.h"}} {
		data, err := os.ReadFile(filepath.Join(overlay, file[0]))
		if err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(output, "src", file[1]), data, 0644); err != nil {
			return err
		}
	}
	return nil
}

func RunPrepare(args []string, errlog io.Writer) error {
	f := flag.NewFlagSet("ek-ra8p1-prepare-fsp", flag.ContinueOnError)
	f.SetOutput(errlog)
	cmake := f.Bool("cmake", false, "select the VS Code CMake project")
	overlay := f.String("overlay", "firmware", "capture overlay source directory")
	if err := f.Parse(args); err != nil {
		return err
	}
	if f.NArg() != 2 {
		return errors.New("expected the pinned Renesas examples directory and a new output directory")
	}
	return prepare(f.Arg(0), f.Arg(1), *overlay, *cmake)
}
