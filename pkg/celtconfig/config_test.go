package celtconfig

import (
	"os"
	"path/filepath"
	"testing"

	"gopkg.in/yaml.v3"

	"github.com/udaltsovkdotru/celt/celtlint"
)

// mustRuleNode parses a single-line-or-mapping YAML snippet into the yaml.Node
// that parseLintRule expects as the rule's value node.
func mustRuleNode(t *testing.T, text string) *yaml.Node {
	t.Helper()
	var n yaml.Node
	if err := yaml.Unmarshal([]byte(text), &n); err != nil {
		t.Fatalf("yaml unmarshal %q: %v", text, err)
	}
	return n.Content[0]
}

// TestParseLintRule guards the parseLintRule contract: the reserved "level"
// key must not leak into the rule's raw custom config, so that configuring
// only a severity keeps the rule's declared defaults (regression for a bug
// where `optional-fields: {level: error}` silently wiped the defaults).
func TestParseLintRule(t *testing.T) {
	tests := []struct {
		name      string
		yaml      string
		wantLvl   celtlint.Level
		wantLevel bool
		wantRaw   bool
	}{
		{name: "shorthand severity", yaml: "error", wantLvl: celtlint.LevelError, wantLevel: true, wantRaw: false},
		{name: "mapping with only level", yaml: "level: error", wantLvl: celtlint.LevelError, wantLevel: true, wantRaw: false},
		{name: "empty mapping", yaml: "{}", wantLvl: 0, wantLevel: false, wantRaw: false},
		{name: "level plus custom config", yaml: "level: warn\nproto3-value: true", wantLvl: celtlint.LevelWarn, wantLevel: true, wantRaw: true},
		{name: "custom config only", yaml: "proto3-value: true", wantLvl: 0, wantLevel: false, wantRaw: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			c := &Config{lint: map[string]LintRuleCfg{}}
			if err := c.parseLintRule("optional-fields", mustRuleNode(t, tt.yaml)); err != nil {
				t.Fatalf("parseLintRule: %v", err)
			}
			rc := c.lint["optional-fields"]
			if got, want := rc.hasLevel, tt.wantLevel; got != want {
				t.Errorf("hasLevel = %v, want %v", got, want)
			} else if tt.wantLevel && rc.level != tt.wantLvl {
				t.Errorf("level = %v, want %v", rc.level, tt.wantLvl)
			}
			if gotRaw := rc.raw != nil; gotRaw != tt.wantRaw {
				t.Errorf("raw present = %v, want %v (raw=%q)", gotRaw, tt.wantRaw, rc.raw)
			}
			// The ConfigProvider must report "unconfigured" when level was
			// not explicitly set, so the analyzer keeps the rule's defaults.
			if _, ok := c.Level("optional-fields"); ok != tt.wantLevel {
				t.Errorf("Level() reported = %v, want %v", ok, tt.wantLevel)
			}
		})
	}
}

// e2eWriteFile creates parent dirs and writes content to path.
func e2eWriteFile(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
	if err := os.WriteFile(path, []byte(content), 0o600); err != nil {
		t.Fatalf("write %s: %v", path, err)
	}
}

// TestLoadUpwardSearch verifies Load finds a config in an ancestor directory
// and that a missing config is not an error.
func TestLoadUpwardSearch(t *testing.T) {
	root := t.TempDir()
	project := filepath.Join(root, "project")
	e2eWriteFile(t, filepath.Join(root, ".celt.yml"), "lint:\n  misspell: error\n")
	cfg, err := Load(project)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if lvl, ok := cfg.Level("misspell"); !ok || lvl != celtlint.LevelError {
		t.Errorf("misspell level = %v (ok=%v), want error", lvl, ok)
	}
	// A directory with no config yields defaults, not an error.
	if _, err := Load(filepath.Join(root, "empty")); err != nil {
		t.Errorf("Load with no config = %v, want nil", err)
	}
}

// TestLoadRejectsMultipleYAMLDocuments verifies a second YAML document holding
// an unknown key is rejected rather than silently ignored.
func TestLoadRejectsMultipleYAMLDocuments(t *testing.T) {
	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, ".celt.yml"), "env: {}\n---\nenv: {variablez: []}\n")
	if _, err := Load(dir); err == nil {
		t.Error("Load accepted a second YAML document")
	}
}

// TestLoadRejectsUnknownTopLevelKey verifies a mistyped top-level section is
// rejected.
func TestLoadRejectsUnknownTopLevelKey(t *testing.T) {
	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, ".celt.yml"), "linnt: {compile: none}\n")
	if _, err := Load(dir); err == nil {
		t.Error("Load accepted an unknown top-level key")
	}
}

// TestLoadYAMLAliases verifies shared aliases across the lint and env sections
// resolve without a parse error.
func TestLoadYAMLAliases(t *testing.T) {
	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, ".celt.yml"), "lint: {compile: &sev error, misspell: *sev}\n")
	if _, err := Load(dir); err != nil {
		t.Errorf("Load rejected valid YAML aliases: %v", err)
	}
}

// stubRule is a minimal celtlint.Rule used to exercise AddRules. It is
// configurable so the config package must accept custom settings for it.
type stubRule struct {
	celtlint.RuleMeta
	configApplied []byte
}

func (*stubRule) Check(*celtlint.Context) {}

func (r *stubRule) ApplyConfig(cfg []byte) error { r.configApplied = cfg; return nil }

func TestAddRulesExtendsKnownAndConfigurable(t *testing.T) {
	// Register a consumer rule and verify the config file can configure it.
	// Use a fresh extraRules slice so other tests in this package are isolated.
	old := extraRules
	t.Cleanup(func() { extraRules = old })
	extraRules = nil
	AddRules(&stubRule{RuleMeta: celtlint.RuleMeta{
		Name:     "consumer-rule",
		Defaults: celtlint.RuleParams{Level: celtlint.LevelWarn, Config: []byte("enabled: true\n")},
	}})

	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, ".celt.yml"), "lint:\n  consumer-rule:\n    level: error\n    custom: 1\n")
	cfg, err := Load(dir)
	if err != nil {
		t.Fatalf("Load with a consumer rule: %v", err)
	}
	if lvl, ok := cfg.Level("consumer-rule"); !ok || lvl != celtlint.LevelError {
		t.Errorf("consumer-rule level = %v (ok=%v), want error", lvl, ok)
	}
	if raw, ok := cfg.Raw("consumer-rule"); !ok || len(raw) == 0 {
		t.Errorf("consumer-rule raw config = %q (ok=%v), want non-empty", raw, ok)
	}
	// An unknown rule must still be rejected even with AddRules in play.
	bad := t.TempDir()
	e2eWriteFile(t, filepath.Join(bad, ".celt.yml"), "lint:\n  not-a-rule: error\n")
	if _, err := Load(bad); err == nil {
		t.Error("Load accepted an unknown lint rule alongside registered ones")
	}
}

// TestWithConfigFileNames verifies WithConfigFileNames overrides the searched
// config file names so a consumer's own filename is found.
func TestWithConfigFileNames(t *testing.T) {
	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, "policy.conf"), "lint:\n  misspell: error\n")

	// Without the option, the custom filename is not found and defaults apply.
	if _, err := Load(dir); err != nil {
		t.Errorf("Load without option = %v, want nil (defaults)", err)
	}
	cfg, err := Load(dir, WithConfigFileNames("policy.conf"))
	if err != nil {
		t.Fatalf("Load with custom name: %v", err)
	}
	if lvl, ok := cfg.Level("misspell"); !ok || lvl != celtlint.LevelError {
		t.Errorf("misspell level = %v (ok=%v), want error", lvl, ok)
	}
}

// TestWithExtraSectionsSurfaces verifies WithExtraSections accepts a consumer's
// top-level section, surfaces it on Config.Extra, and that the node is
// decodable (including through a YAML alias defined elsewhere in the document).
func TestWithExtraSectionsSurfaces(t *testing.T) {
	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, ".celt.yml"), "fmt: {indent: &text '  '}\npaths:\n  out: *text\n")

	// Without the option the extra section is rejected as unknown.
	if _, err := Load(dir); err == nil {
		t.Error("Load accepted an unlisted top-level section")
	}
	cfg, err := Load(dir, WithExtraSections("paths"))
	if err != nil {
		t.Fatalf("Load with extra sections: %v", err)
	}
	node, ok := cfg.Extra["paths"]
	if !ok {
		t.Fatalf("cfg.Extra missing %q (extra=%v)", "paths", cfg.Extra)
	}
	var paths struct {
		Out string `yaml:"out"`
	}
	if err := node.Decode(&paths); err != nil {
		t.Fatalf("decode extra section: %v", err)
	}
	if paths.Out != "  " {
		t.Errorf("decoded out = %q, want %q (alias resolved)", paths.Out, "  ")
	}
	// No fmt config was requested here, but celt's own sections still parse.
	if len(cfg.Rules()) == 0 {
		t.Error("expected the fmt.indent rule to still be parsed")
	}
}

// TestWithExtraSectionsStrictness verifies an extra section is accepted only
// when listed, and that the core validation (unknown lint rule, unknown key)
// is retained alongside it.
func TestWithExtraSectionsStrictness(t *testing.T) {
	dir := t.TempDir()
	e2eWriteFile(t, filepath.Join(dir, ".celt.yml"),
		"paths: {}\nlint: {compile: &sev error, misspell: *sev}\nalerts: {}\n")

	if _, err := Load(dir, WithExtraSections("paths")); err == nil {
		t.Error("Load accepted the unlisted \"alerts\" section")
	}
	// Listing both extra sections makes the config valid; the core lint
	// validation (YAML alias severity) still applies.
	cfg, err := Load(dir, WithExtraSections("paths", "alerts"))
	if err != nil {
		t.Fatalf("Load with all extra sections: %v", err)
	}
	if _, ok := cfg.Extra["paths"]; !ok {
		t.Error("cfg.Extra missing paths")
	}
	if _, ok := cfg.Extra["alerts"]; !ok {
		t.Error("cfg.Extra missing alerts")
	}
	if lvl, ok := cfg.Level("misspell"); !ok || lvl != celtlint.LevelError {
		t.Errorf("misspell level = %v (ok=%v), want error (alias severity)", lvl, ok)
	}
}
