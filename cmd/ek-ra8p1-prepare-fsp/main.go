package main

import (
	"errors"
	"flag"
	"fmt"
	"os"

	"github.com/asari194617/ek-ra8p1-emulator/internal/emulator"
)

func main() {
	if err := emulator.RunPrepare(os.Args[1:], os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "ek-ra8p1-prepare-fsp:", err)
		os.Exit(2)
	}
}
