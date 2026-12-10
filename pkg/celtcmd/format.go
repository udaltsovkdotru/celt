// Package celtcmd exposes the generic celt format and lint CLI drivers as
// importable functions, so external consumers can reuse them instead of
// re-implementing the command loop. The drivers own the read/format/fix
// orchestration and dirty accounting; callers supply the analyzer / config
// loader and map the returned outcome to their own exit-code policy.
package celtcmd

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/udaltsovkdotru/celt/celtfmt"
)

// FormatMode selects how RunFormat and FormatFile behave.
type FormatMode int

const (
	// FormatPrint prints the formatted result to stdout (the default).
	FormatPrint FormatMode = iota
	// FormatWrite rewrites the source file in place.
	FormatWrite
	// FormatCheck reports files that are not formatted without writing.
	FormatCheck
)

// ConfigLoader resolves a format config from a directory (the project root of
// a target file). It is how the format driver resolves each file's config from
// its own directory, matching the CLI's per-file behavior.
type ConfigLoader func(dir string) (celtfmt.Config, error)

// RunFormat formats each file (or stdin "-") in the given mode and returns the
// number of files left dirty and the first error encountered. Per-file errors
// are reported to stderr and do not stop the loop. The caller decides the exit
// code: a non-zero dirty count under FormatCheck is an error, otherwise a
// non-nil err is.
func RunFormat(files []string, mode FormatMode, loader ConfigLoader) (dirty int, err error) {
	for _, f := range files {
		wasDirty, ferr := formatOneFile(f, mode, loader)
		if ferr != nil {
			err = ferr
			continue
		}
		if wasDirty {
			fmt.Fprintln(os.Stderr, f)
			dirty++
		}
	}
	return dirty, err
}

// formatOneFile formats a single file (or stdin) in the given mode, returning
// whether it was dirty and any error (already reported to stderr).
func formatOneFile(f string, mode FormatMode, loader ConfigLoader) (wasDirty bool, err error) {
	if f == "-" && mode == FormatWrite {
		// Reject before reading stdin: there is no file to write on stdin,
		// and waiting on an open stdin would hang the command.
		fmt.Fprintln(os.Stderr, "format: -: --write requires a file, not stdin")
		return false, errors.New("stdin write not supported")
	}
	// Resolve the config from the target file's project (not the launch
	// directory) so an absolute path formatted from a parent uses the same
	// style as the project. Stdin uses the working directory. Validate the
	// config before writing any file or reading stdin so an invalid config is
	// reported without blocking on an open stdin pipe.
	fileCfg, ferr := loader(filepath.Dir(f))
	if ferr != nil {
		fmt.Fprintf(os.Stderr, "format: %s: %v\n", f, ferr)
		return false, ferr
	}
	src, rerr := ReadInput(f)
	if rerr != nil {
		fmt.Fprintf(os.Stderr, "format: %s: %v\n", f, rerr)
		return false, rerr
	}
	return FormatFile(f, src, fileCfg, mode)
}

// ReadInput reads a file's content, or stdin when f is "-".
func ReadInput(f string) ([]byte, error) {
	if f == "-" {
		return io.ReadAll(os.Stdin)
	}
	return os.ReadFile(f)
}

// FormatFile formats src with cfg in the given mode, returning whether the
// source was dirty. FormatCheck reports dirtiness without writing; FormatWrite
// rewrites the file when changed; FormatPrint prints the formatted result to
// stdout.
func FormatFile(f string, src []byte, cfg celtfmt.Config, mode FormatMode) (wasDirty bool, err error) {
	formatted, ferr := celtfmt.Format(string(src), cfg)
	if ferr != nil {
		return false, ferr
	}
	changed := formatted != string(src)
	switch mode {
	case FormatCheck:
		return changed, nil
	case FormatWrite:
		if changed {
			return true, celtfmt.WriteFile(f, []byte(formatted))
		}
		return false, nil
	default:
		// Report a failed stdout write (e.g. redirected to a full device) as an
		// error rather than claiming success with no output produced.
		if _, werr := fmt.Print(formatted); werr != nil {
			return false, fmt.Errorf("write stdout: %w", werr)
		}
		return false, nil
	}
}
