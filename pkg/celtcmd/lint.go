package celtcmd

import (
	"fmt"
	"os"

	"github.com/udaltsovkdotru/celt/celtfmt"
	"github.com/udaltsovkdotru/celt/celtlint"
)

// LintResult reports the outcome of a lint run.
type LintResult struct {
	// Fixed is the number of files whose fixes were applied (only when
	// RunLint is called with fix=true).
	Fixed int
	// HadError reports whether any error-severity finding was seen (after
	// fixing, when applicable). The caller typically maps it to a non-zero
	// exit code.
	HadError bool
}

// RunLint reads, analyzes, optionally fixes, and renders the given files with
// the analyzer, owning the full command loop. It renders findings and the
// summary to stderr. When fix is true it applies the compile-error-guarded
// fixes and re-analyzes before rendering. It returns an error when a file
// cannot be read or a fixed file cannot be written. binName names the program
// in the rendered summary.
func RunLint(an *celtlint.Analyzer, files []string, fix bool, binName string) (LintResult, error) {
	if binName == "" {
		binName = "celt"
	}
	results, hadError, err := analyzeFiles(an, files)
	if err != nil {
		return LintResult{HadError: hadError}, err
	}
	res := LintResult{HadError: hadError}
	if fix {
		fixed, err := fixLintResults(an, results)
		if err != nil {
			return res, err
		}
		res.Fixed = fixed
		res.HadError = reanalyze(an, results)
		fmt.Fprint(os.Stderr, celtlint.RenderAll(results))
		fmt.Fprintf(os.Stderr, "fixed %d file(s)\n", fixed)
		return res, nil
	}
	fmt.Fprint(os.Stderr, celtlint.RenderAll(results))
	renderSummary(results, binName)
	return res, nil
}

// analyzeFiles reads and analyzes each file, returning the linted sources and
// whether an error-severity finding was seen. It returns a non-nil error when
// a file could not be read.
func analyzeFiles(analyzer *celtlint.Analyzer, files []string) (results []celtlint.LintedSource, hadError bool, err error) {
	results = make([]celtlint.LintedSource, 0, len(files))
	for _, f := range files {
		content, rerr := os.ReadFile(f)
		if rerr != nil {
			fmt.Fprintf(os.Stderr, "celt lint: %s: %v\n", f, rerr)
			return nil, false, rerr
		}
		findings := analyzer.Analyze(f, string(content))
		for i := range findings {
			if findings[i].IsError() {
				hadError = true
			}
		}
		results = append(results, celtlint.LintedSource{Name: f, Content: string(content), Findings: findings})
	}
	return results, hadError, nil
}

// fixLintResults applies each file's suggested fixes, rejecting edits that
// introduce a new compile error. It returns the number of files fixed and a
// non-nil error if writing a fixed file fails.
func fixLintResults(analyzer *celtlint.Analyzer, results []celtlint.LintedSource) (fixed int, err error) {
	for i := range results {
		newSrc, _, applied := celtlint.ApplyFixes(results[i].Content, results[i].Findings)
		if !applied {
			continue
		}
		// A candidate fix must not make a file more invalid. The compiler
		// is consulted directly (independently of whether the compile rule
		// is enabled), so an edit that introduces a NEW compile error is
		// rejected even when the original already has one (e.g. an
		// unrelated `&& bogus`) or when compile findings are disabled.
		if introducesNewCompileError(analyzer.CompileErrors(newSrc), analyzer.CompileErrors(results[i].Content)) {
			continue
		}
		if werr := celtfmt.WriteFile(results[i].Name, []byte(newSrc)); werr != nil {
			fmt.Fprintf(os.Stderr, "celt lint: fix %s: %v\n", results[i].Name, werr)
			return fixed, werr
		}
		results[i].Content = newSrc
		fixed++
	}
	return fixed, nil
}

// reanalyze re-lints the (possibly fixed) in-memory sources, updating their
// findings in place, and reports whether any error-severity finding remains.
func reanalyze(analyzer *celtlint.Analyzer, results []celtlint.LintedSource) bool {
	hadError := false
	for i := range results {
		results[i].Findings = analyzer.Analyze(results[i].Name, results[i].Content)
		for j := range results[i].Findings {
			if results[i].Findings[j].IsError() {
				hadError = true
			}
		}
	}
	return hadError
}

// renderSummary prints the aggregate check/error/warning/fixable stats.
func renderSummary(results []celtlint.LintedSource, prog string) {
	var stats celtlint.Stats
	stats.Checked = len(results)
	for _, r := range results {
		for i := range r.Findings {
			if r.Findings[i].IsError() {
				stats.Errors++
			} else {
				stats.Warnings++
			}
			if r.Findings[i].IsFix() {
				stats.Fixable++
			}
		}
	}
	fmt.Fprintln(os.Stderr, celtlint.Summary(stats, prog))
}

// introducesNewCompileError reports whether newErrs introduces a compiler error
// that was not already present at the same frequency in oldErrs. An error whose
// message never appeared before is new, as is an error that appears more often
// than it did before (e.g. a second incompatible ternary). When the counts all
// match, the fix neither adds nor removes an error, so it is allowed. Comparing
// occurrences rather than distinct messages keeps a candidate from slipping
// through when the original file already contained the same kind of error.
func introducesNewCompileError(newErrs, oldErrs []string) bool {
	oldCount := make(map[string]int, len(oldErrs))
	for _, e := range oldErrs {
		oldCount[e]++
	}
	newCount := make(map[string]int, len(newErrs))
	for _, e := range newErrs {
		newCount[e]++
	}
	for msg, n := range newCount {
		if n > oldCount[msg] {
			return true
		}
	}
	return false
}
