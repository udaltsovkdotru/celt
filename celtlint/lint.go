package celtlint

import (
	"sync"

	"cel.dev/cel-go/cel"
	"cel.dev/cel-go/common"
	descriptorpb "google.golang.org/protobuf/types/descriptorpb"

	"github.com/udaltsovkdotru/celt/celtfmt"
	"github.com/udaltsovkdotru/celt/celtindex"
	"github.com/udaltsovkdotru/celt/celtplugin"
)

// RuleParams is the configuration of a lint rule: its severity level and any
// rule-specific config. It is the default value a rule declares, and the shape
// into which overrides are merged.
type RuleParams struct {
	// Level is the severity a rule reports. LevelOff disables the rule.
	Level Level
	// Config is the rule's configuration as raw bytes. May be nil when the
	// rule has no config.
	Config []byte
}

// RuleMeta is the static metadata of a lint rule: its name, description and
// default configuration. Rules embed it (as a value) to satisfy Rule. Meta()
// returns RuleMeta via the shared celtplugin.Meta.
type RuleMeta = celtplugin.Meta[RuleParams]

type Rule interface {
	Meta() RuleMeta
	Check(ctx *Context)
}

// ConfigProvider supplies the per-rule configuration overrides. Consumers
// implement it (typically backed by their own config file) and pass it via
// WithConfigProvider.
type ConfigProvider interface {
	// Level returns the configured level override for a rule by name. The bool
	// reports whether the rule was explicitly configured.
	Level(name string) (Level, bool)
	// Raw returns the raw config bytes override for a rule, if it has custom
	// config.
	Raw(name string) ([]byte, bool)
}

// Configurable is implemented by a Rule that accepts per-rule configuration.
// The framework applies the rule's effective config (defaults merged with
// overrides) via ApplyConfig before the rule runs.
type Configurable interface {
	Rule
	celtplugin.Configurable
}

// Context carries the state a rule's Check method works against: the
// environment, source, the compiled (checked) AST and its issues, the
// environment index, and the findings reported so far.
type Context struct {
	Env      *cel.Env
	Source   common.Source
	Ast      *cel.Ast
	Err      *cel.Issues
	Index    *celtindex.Index
	Findings []Finding
}

// CompileFailed reports whether compilation produced errors.
func (c *Context) CompileFailed() bool {
	return c.Err != nil && len(c.Err.Errors()) > 0
}

// Report appends a single finding.
func (c *Context) Report(f *Finding) { c.Findings = append(c.Findings, *f) }

// ReportAll appends a set of findings.
func (c *Context) ReportAll(fs []Finding) { c.Findings = append(c.Findings, fs...) }

type Option func(*Config)

type Config struct {
	fdset    *descriptorpb.FileDescriptorSet
	provider ConfigProvider
	rules    []Rule
	fmtCfg   celtfmt.Config
}

func WithDescriptor(fdset *descriptorpb.FileDescriptorSet) Option {
	return func(c *Config) { c.fdset = fdset }
}

func WithRules(rules ...Rule) Option {
	return func(c *Config) { c.rules = append(c.rules, rules...) }
}

// WithConfigProvider supplies the per-rule configuration overrides.
func WithConfigProvider(p ConfigProvider) Option {
	return func(c *Config) { c.provider = p }
}

// WithFormatConfig supplies the celtfmt configuration used to render the
// desugared expansion of a macro invocation in hover. When nil, the default
// celtfmt layout applies.
func WithFormatConfig(cfg celtfmt.Config) Option {
	return func(c *Config) { c.fmtCfg = cfg }
}

type Analyzer struct {
	env       *cel.Env
	trackEnv  *cel.Env
	fdset     *descriptorpb.FileDescriptorSet
	index     *celtindex.Index
	provider  ConfigProvider
	rules     []Rule
	fmtCfg    celtfmt.Config
	buildOnce sync.Once
}

func New(env *cel.Env, opts ...Option) (*Analyzer, error) {
	c := &Config{}
	for _, o := range opts {
		o(c)
	}
	a := &Analyzer{env: env, provider: c.provider, fdset: c.fdset, fmtCfg: c.fmtCfg}
	// Macro expansion hover relies on the checked AST recording macro calls,
	// which only happens when the env was built with macro call tracking. Derive
	// a tracking env for the hover compile (preserving the caller's env for all
	// other analysis); if the extension fails, hover simply omits expansions.
	if te, err := env.Extend(cel.EnableMacroCallTracking()); err == nil {
		a.trackEnv = te
	}
	a.rules = append(a.rules, c.rules...)
	for _, r := range a.rules {
		cfg := a.effectiveConfig(r)
		if cr, ok := r.(Configurable); ok {
			if err := cr.ApplyConfig(cfg.Config); err != nil {
				return nil, err
			}
		}
	}
	return a, nil
}

// ensureBuilt builds the environment index and hover docs on first use,
// memoized. The CLI linter analyzes once per process, so a lazy build avoids
// the cost when no analysis happens; the long-lived LSP server triggers it on
// its first document, i.e. near startup. The build is synchronized so that
// concurrent first use (e.g. parallel LSP requests) builds the index/docs
// exactly once and no caller observes a partially-initialized analyzer.
func (a *Analyzer) ensureBuilt() {
	a.buildOnce.Do(func() {
		a.index = celtindex.Build(a.env, a.fdset)
	})
}

// effectiveConfig merges a rule's declared defaults with the provider
// overrides.
func (a *Analyzer) effectiveConfig(r Rule) RuleParams {
	meta := r.Meta()
	cfg := meta.Defaults
	if a.provider == nil {
		return cfg
	}
	if lvl, ok := a.provider.Level(meta.Name); ok {
		cfg.Level = lvl
	}
	if raw, ok := a.provider.Raw(meta.Name); ok {
		cfg.Config = raw
	}
	return cfg
}

// Analyze lints the content at path and returns its findings.
func (a *Analyzer) Analyze(path, content string) []Finding {
	return a.AnalyzeSource(common.NewStringSource(content, path))
}

// AnalyzeSource lints a source and returns its findings.
func (a *Analyzer) AnalyzeSource(src common.Source) []Finding {
	a.ensureBuilt()
	ctx := &Context{
		Env:    a.env,
		Source: src,
		Index:  a.index,
	}
	ctx.Ast, ctx.Err = a.env.CompileSource(src)
	for _, r := range a.rules {
		cfg := a.effectiveConfig(r)
		if cfg.Level == LevelOff {
			continue
		}
		before := len(ctx.Findings)
		r.Check(ctx)
		// Fill in the rule's effective level (its default, or a config-provider
		// override) for findings the rule reported without an explicit severity.
		// A rule that declares Defaults.Level therefore yields findings at that
		// level even when no provider overrides it; an explicitly-set finding
		// level is left as the rule chose.
		for i := before; i < len(ctx.Findings); i++ {
			if ctx.Findings[i].Level == 0 {
				ctx.Findings[i].Level = cfg.Level
			}
		}
	}
	return ctx.Findings
}

// CompileErrors compiles content with the environment's compiler, independent
// of whether the compile rule is enabled, and returns the unique compiler error
// messages. It is used to verify that a candidate fix does not introduce a new
// compile error: because the check bypasses the configurable compile rule, it
// still catches an invalid edit even when compile findings are disabled.
func (a *Analyzer) CompileErrors(content string) []string {
	if a.env == nil {
		return nil
	}
	_, iss := a.env.Compile(content)
	if iss == nil || len(iss.Errors()) == 0 {
		return nil
	}
	// One entry per error occurrence (not deduplicated by message): the fix
	// guard needs to tell a newly-added occurrence of an already-present error
	// (e.g. a second incompatible ternary) apart from the pre-existing ones.
	out := make([]string, 0, len(iss.Errors()))
	for _, e := range iss.Errors() {
		if e == nil || e.Message == "" {
			continue
		}
		out = append(out, e.Message)
	}
	return out
}

// Env returns the environment the analyzer was built with.
func (a *Analyzer) Env() *cel.Env { return a.env }

// TrackEnv returns the environment derived for macro-call tracking, or the base
// environment when tracking could not be enabled.
func (a *Analyzer) TrackEnv() *cel.Env {
	if a.trackEnv != nil {
		return a.trackEnv
	}
	return a.env
}

// Index returns the environment's structural + documentation index, building it
// on first use.
func (a *Analyzer) Index() *celtindex.Index {
	a.ensureBuilt()
	return a.index
}

// FormatConfig returns the celtfmt configuration used to render hover.
func (a *Analyzer) FormatConfig() celtfmt.Config { return a.fmtCfg }

// Completion returns the candidate index items at line/char in content. The
// completion engine (and the locally bound comprehension/cel.bind variables it
// now resolves) lives entirely in the index package; the linter simply forwards.
func (a *Analyzer) Completion(content string, line, char int) []celtindex.CompletionItem {
	a.ensureBuilt()
	return a.index.Completion(content, line, char)
}
