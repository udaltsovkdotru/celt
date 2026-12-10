// Package celtconfig loads the generic celt configuration (.celt.yml / .celt.yaml)
// into a value that implements celtfmt.Config (the enabled format rules) and
// celtlint.ConfigProvider (per-rule lint levels and custom configuration). It is
// intentionally generic — it carries no knowledge of any particular consumer's
// message vocabulary — so external consumers can reuse it instead of re-parsing
// their own config file.
package celtconfig

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"gopkg.in/yaml.v3"

	"cel.dev/cel-go/cel"
	descriptorpb "google.golang.org/protobuf/types/descriptorpb"

	"github.com/udaltsovkdotru/celt/celtfmt"
	fmtrules "github.com/udaltsovkdotru/celt/celtfmt/rules"
	"github.com/udaltsovkdotru/celt/celtlint"
	lintrules "github.com/udaltsovkdotru/celt/celtlint/rules"
	configenv "github.com/udaltsovkdotru/celt/pkg/config"
)

// configFileNames lists the config file names celt looks for while walking up
// from the current directory.
var configFileNames = []string{".celt.yaml", ".celt.yml", "celt.yaml", "celt.yml"}

// extraRules are additional lint rules registered by consumers beyond the
// built-in set. They become known/configurable in the config file so a rule a
// consumer registers is accepted and its custom settings validated.
var extraRules []celtlint.Rule

// AddRules registers additional lint rules beyond the built-in celtlint/rules
// set, making them known (and, when they implement celtlint.Configurable,
// configurable) in the config file. It must be called before Load, typically
// from an init or a package-level var in the consumer.
func AddRules(rules ...celtlint.Rule) {
	extraRules = append(extraRules, rules...)
}

// Option configures Load.
type Option func(*options)

type options struct {
	// fileNames overrides the config file names searched for, when non-empty.
	fileNames []string
	// extra holds additional top-level section names that Load accepts (and
	// surfaces on Config.Extra) instead of rejecting as unknown.
	extra map[string]bool
}

// WithConfigFileNames overrides the config file names the loader searches for
// while walking up from the start directory. When unset, Load searches for the
// default names (.celt.yaml / .celt.yml / celt.yaml / celt.yml).
func WithConfigFileNames(names ...string) Option {
	return func(o *options) { o.fileNames = append(o.fileNames, names...) }
}

// WithExtraSections accepts the given additional top-level section names,
// which Load neither rejects nor parses itself; instead each present section is
// surfaced on Config.Extra as a raw yaml.Node so the consumer can decode its
// own domain configuration from the same document. Only sections listed here
// are allowed; an unlisted top-level key is still rejected as unknown.
func WithExtraSections(names ...string) Option {
	return func(o *options) {
		if o.extra == nil {
			o.extra = map[string]bool{}
		}
		for _, n := range names {
			o.extra[n] = true
		}
	}
}

// severity names accepted in the lint section.
var severityNames = map[string]celtlint.Level{
	"none":  celtlint.LevelOff,
	"warn":  celtlint.LevelWarn,
	"error": celtlint.LevelError,
}

// knownLintRules is the set of rule names the config file may configure,
// derived from the built-in lint rules plus any consumer-registered ones, so a
// mistyped name is rejected rather than silently ignored.
func knownLintRules() map[string]bool {
	m := map[string]bool{}
	for _, r := range lintrules.All() {
		m[r.Meta().Name] = true
	}
	for _, r := range extraRules {
		m[r.Meta().Name] = true
	}
	return m
}

// configurableLintRules is the set of lint rules that accept custom
// configuration, so a settings block under a non-configurable rule (which
// would otherwise ignore it) is rejected instead of silently unapplied.
func configurableLintRules() map[string]bool {
	m := map[string]bool{}
	for _, r := range lintrules.All() {
		if _, ok := r.(celtlint.Configurable); ok {
			m[r.Meta().Name] = true
		}
	}
	for _, r := range extraRules {
		if _, ok := r.(celtlint.Configurable); ok {
			m[r.Meta().Name] = true
		}
	}
	return m
}

// fileConfig is the on-disk YAML shape.
type fileConfig struct {
	Fmt  map[string]yaml.Node `yaml:"fmt"`
	Lint map[string]yaml.Node `yaml:"lint"`
}

// Config implements celtfmt.Config (the enabled format rules), celtlint's
// ConfigProvider (per-rule lint levels + custom config), and carries the
// declarative CEL environment parsed from the env section.
type Config struct {
	fmtRules   []celtfmt.FormatRule
	fmtEnabled map[string]bool
	lint       map[string]LintRuleCfg
	env        *configenv.Env
	// Extra holds the raw top-level sections the consumer allowed via
	// WithExtraSections that are present in the config file. Each node is
	// decoded from the original document so YAML aliases resolve; consumers
	// decode it into their own types. Nil when no extra sections are present
	// or configured.
	Extra map[string]yaml.Node
}

// LintRuleCfg is the parsed configuration of a single lint rule: its severity
// override and any custom config bytes.
type LintRuleCfg struct {
	level    celtlint.Level
	hasLevel bool
	raw      []byte
}

// EnvOptions builds the CEL environment options from the declarative env
// section (extensions, container, variables, functions, macros, types) and,
// when present, the descriptor type set.
func (c Config) EnvOptions(fdset *descriptorpb.FileDescriptorSet) ([]cel.EnvOption, error) {
	var opts []cel.EnvOption
	if c.env != nil {
		o, err := c.env.Options()
		if err != nil {
			return nil, err
		}
		opts = append(opts, o...)
	}
	if fdset != nil {
		opts = append([]cel.EnvOption{cel.TypeDescs(fdset)}, opts...)
	}
	return opts, nil
}

// Rules implements celtfmt.Config.
func (c Config) Rules() []celtfmt.FormatRule { return c.fmtRules }

// Enabled implements celtfmt.RuleConfig, reporting a format rule's explicit
// enabled/disabled override from the config file.
func (c Config) Enabled(name string) (enabled, configured bool) {
	if v, ok := c.fmtEnabled[name]; ok {
		return v, true
	}
	return false, false
}

// Level implements celtlint.ConfigProvider.
func (c Config) Level(name string) (celtlint.Level, bool) {
	if r, ok := c.lint[name]; ok {
		return r.level, r.hasLevel
	}
	return 0, false
}

// Raw implements celtlint.ConfigProvider.
func (c Config) Raw(name string) ([]byte, bool) {
	if r, ok := c.lint[name]; ok {
		return r.raw, r.raw != nil
	}
	return nil, false
}

// Load loads settings from the first config file found (or defaults if none
// present) into a Config that implements celtfmt.Config and
// celtlint.ConfigProvider. startDir is the directory to begin the upward search
// from; an empty string means the process working directory. Options customize
// the searched file names and allow additional top-level sections; with no
// options the default celt behavior applies.
func Load(startDir string, opts ...Option) (Config, error) {
	o := options{}
	for _, opt := range opts {
		opt(&o)
	}
	names := o.fileNames
	if len(names) == 0 {
		names = configFileNames
	}
	path := findConfig(startDir, names)
	cfg := &Config{lint: map[string]LintRuleCfg{}}
	if path == "" {
		return *cfg, nil
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return Config{}, err
	}
	if err := cfg.parse(data, o.extra); err != nil {
		return Config{}, err
	}
	return *cfg, nil
}

func (c *Config) parse(data []byte, allowedExtra map[string]bool) error {
	// A second YAML document would be silently ignored by yaml.Unmarshal,
	// letting an unknown key in it slip past validation. The config format
	// holds a single document, so reject any additional one.
	dec := yaml.NewDecoder(bytes.NewReader(data))
	var docCount int
	for {
		var doc any
		err := dec.Decode(&doc)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return fmt.Errorf("parse config: %w", err)
		}
		docCount++
		if docCount > 1 {
			return fmt.Errorf("parse config: multiple YAML documents are not supported")
		}
	}
	// Reject unknown top-level sections (e.g. "linnt") so a mistyped key does
	// not leave intended settings silently unapplied. Sections the consumer
	// allowed via WithExtraSections are accepted (and surfaced on Extra).
	known := map[string]bool{"fmt": true, "lint": true, "env": true}
	for name := range allowedExtra {
		known[name] = true
	}
	if err := rejectUnknownKeys(data, known, "config"); err != nil {
		return err
	}
	var file fileConfig
	if err := yaml.Unmarshal(data, &file); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	env, err := configenv.ParseEnv(data)
	if err != nil {
		return err
	}
	c.env = env
	for _, name := range sortedKeys(file.Fmt) {
		node := file.Fmt[name]
		if err := c.parseFmtRule(name, &node); err != nil {
			return err
		}
	}
	for _, name := range sortedKeys(file.Lint) {
		node := file.Lint[name]
		if err := c.parseLintRule(name, &node); err != nil {
			return err
		}
	}
	return c.parseExtra(data, allowedExtra)
}

// parseExtra surfaces the consumer's allowed extra sections as raw nodes,
// decoded from the original document so YAML aliases resolve for the consumer.
func (c *Config) parseExtra(data []byte, allowedExtra map[string]bool) error {
	if len(allowedExtra) == 0 {
		return nil
	}
	var root map[string]yaml.Node
	if err := yaml.Unmarshal(data, &root); err != nil {
		return fmt.Errorf("parse config: %w", err)
	}
	for name := range allowedExtra {
		if node, ok := root[name]; ok {
			if c.Extra == nil {
				c.Extra = map[string]yaml.Node{}
			}
			c.Extra[name] = node
		}
	}
	return nil
}

// sortedKeys returns a map's keys in sorted order so rule processing (and thus
// the fmt rule list) is deterministic across runs.
func sortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	slices.Sort(keys)
	return keys
}

func (c *Config) parseFmtRule(name string, node *yaml.Node) error {
	switch name {
	case "indent":
		var s string
		if err := node.Decode(&s); err != nil {
			return fmt.Errorf("fmt.%s: %w", name, err)
		}
		c.fmtRules = append(c.fmtRules, fmtrules.NewIndentRule(s))
	case "width":
		var n int
		if err := node.Decode(&n); err != nil {
			return fmt.Errorf("fmt.%s: %w", name, err)
		}
		c.fmtRules = append(c.fmtRules, fmtrules.NewWidthRule(n))
	case "break-operators":
		var enabled bool
		if err := node.Decode(&enabled); err != nil {
			return fmt.Errorf("fmt.%s: %w", name, err)
		}
		c.fmtRules = append(c.fmtRules, fmtrules.NewBreakOperatorsRule())
		if c.fmtEnabled == nil {
			c.fmtEnabled = map[string]bool{}
		}
		c.fmtEnabled["break-operators"] = enabled
	default:
		return fmt.Errorf("fmt.%s: unknown format rule", name)
	}
	return nil
}

// parseLintRule parses a single lint rule entry, applying the strict
// validation: a YAML alias is dereferenced, an unknown rule name is rejected,
// a shorthand severity is accepted, and custom settings on a non-configurable
// rule are rejected.
func (c *Config) parseLintRule(name string, node *yaml.Node) error {
	// Dereference a YAML alias so a severity shared via an anchor (e.g.
	// `misspell: *sev`) is seen as its scalar value rather than an alias node.
	for node.Kind == yaml.AliasNode && node.Alias != nil {
		node = node.Alias
	}
	if !knownLintRules()[name] {
		return fmt.Errorf("lint.%s: unknown lint rule", name)
	}
	rc := LintRuleCfg{}
	// Support the shorthand <name>: <severity>, keeping default config.
	if node.Kind == yaml.ScalarNode {
		sev := strings.TrimSpace(node.Value)
		lvl, ok := severityNames[sev]
		if !ok {
			return fmt.Errorf("lint.%s: unknown severity %q", name, sev)
		}
		rc.level = lvl
		rc.hasLevel = true
		c.lint[name] = rc
		return nil
	}
	// Full form: a mapping with level and optional custom config. Decode the
	// node in the original document's anchor context so YAML aliases (e.g.
	// `lint: {compile: &sev error, misspell: *sev}`) resolve; re-encoding the
	// raw node before decoding would drop the anchor definitions and fail on
	// the alias.
	var m map[string]any
	if err := node.Decode(&m); err != nil {
		return fmt.Errorf("lint.%s: %w", name, err)
	}
	if lvlVal, ok := m["level"]; ok {
		lvlStr, ok := lvlVal.(string)
		if !ok {
			return fmt.Errorf("lint.%s: level must be a severity name", name)
		}
		lvl, ok := severityNames[strings.TrimSpace(lvlStr)]
		if !ok {
			return fmt.Errorf("lint.%s: unknown severity %q", name, lvlStr)
		}
		rc.level = lvl
		rc.hasLevel = true
		// The reserved "level" key is not part of the rule's custom config.
		delete(m, "level")
	}
	// If nothing remains besides the (now-removed) level key, there is no
	// custom config: leave raw nil so the rule's declared defaults are kept.
	if len(m) == 0 {
		rc.raw = nil
	} else {
		// A rule that cannot consume custom settings must reject them here;
		// otherwise they would be silently ignored. Name the offending key.
		if !configurableLintRules()[name] {
			keys := sortedKeys(m)
			return fmt.Errorf("lint.%s: unknown config key %q", name, keys[0])
		}
		// Re-encode the resolved (alias-expanded) mapping so the rule receives
		// valid, self-contained config.
		resolved, err := yaml.Marshal(m)
		if err != nil {
			return fmt.Errorf("lint.%s: %w", name, err)
		}
		rc.raw = resolved
	}
	c.lint[name] = rc
	return nil
}

// rejectUnknownKeys reports the first top-level key of data that is not in
// known, so a misspelled section is rejected rather than ignored.
func rejectUnknownKeys(data []byte, known map[string]bool, ctx string) error {
	var m map[string]yaml.Node
	if err := yaml.Unmarshal(data, &m); err != nil {
		return nil // the structured decode below reports the parse error
	}
	for k := range m {
		if !known[k] {
			return fmt.Errorf("%s: unknown key %q", ctx, k)
		}
	}
	return nil
}

// findConfig searches upward from startDir (the process working directory when
// empty) for the first project config file, testing names in order.
func findConfig(startDir string, names []string) string {
	dir := startDir
	if dir == "" {
		var err error
		dir, err = os.Getwd()
		if err != nil {
			return ""
		}
	} else if !filepath.IsAbs(dir) {
		// Resolve a relative start directory against the working directory so
		// the upward walk reaches the project root instead of stopping at ".".
		abs, err := filepath.Abs(dir)
		if err != nil {
			return ""
		}
		dir = abs
	}
	for {
		for _, name := range names {
			p := filepath.Join(dir, name)
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}
