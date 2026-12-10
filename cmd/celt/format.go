package main

import (
	"flag"
	"fmt"
	"os"

	"github.com/udaltsovkdotru/celt/celtfmt"
	"github.com/udaltsovkdotru/celt/pkg/celtcmd"
	"github.com/udaltsovkdotru/celt/pkg/celtconfig"
)

// runFormat implements the "format" subcommand as a thin wrapper over the
// generic celtcmd format driver, mapping its outcome to the CLI exit-code
// policy.
func runFormat(args []string) int {
	fs := flag.NewFlagSet("format", flag.ContinueOnError)
	fs.SetOutput(os.Stderr)
	write := fs.Bool("write", false, "write result to the source file instead of stdout")
	check := fs.Bool("check", false, "report files that are not formatted and exit 1 (no writes)")
	fs.Usage = func() { subUsage(fs, "usage: celt format [flags]", "Format .cel files.") }
	if err := fs.Parse(args); err != nil {
		return helpExit(err)
	}

	if *write && *check {
		fmt.Fprintln(os.Stderr, "format: --write and --check are mutually exclusive")
		fs.Usage()
		return 2
	}
	mode := celtcmd.FormatPrint
	switch {
	case *write:
		mode = celtcmd.FormatWrite
	case *check:
		mode = celtcmd.FormatCheck
	}
	files := fs.Args()
	if len(files) == 0 {
		files = []string{"-"}
	}

	loader := func(dir string) (celtfmt.Config, error) {
		cfg, err := celtconfig.Load(dir)
		if err != nil {
			return nil, err
		}
		return cfg, nil
	}
	dirty, err := celtcmd.RunFormat(files, mode, loader)
	if dirty > 0 {
		// --check reports files that need formatting and exits 1.
		if mode == celtcmd.FormatCheck {
			fmt.Fprintf(os.Stderr, "format: %d file(s) not formatted\n", dirty)
			return 1
		}
		// --write reports files it rewrote as a successful operation (exit 0).
		fmt.Fprintf(os.Stderr, "format: %d file(s) rewritten\n", dirty)
	}
	if err != nil {
		return 1
	}
	return 0
}
