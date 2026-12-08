package docgraph

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gopkg.in/yaml.v3"
)

// DocsConfigRelPath is the project documentation config. Without it the
// repository keeps the legacy rules: no outside-home lint, no baseline, and
// no domain/shape checks.
const DocsConfigRelPath = ".tusker/docs.yaml"

// domainSlug is the shape of a configured domain: it names a folder.
var domainSlug = regexp.MustCompile(`^[a-z0-9]+(?:-[a-z0-9]+)*$`)

// DefaultTopics is the closed topic list used when a project names none.
var DefaultTopics = []string{"architecture", "performance", "quality", "cost", "reliability", "storage", "security", "build", "deploy", "agents", "product", "data"}

// DefaultAllowOutsideHome lists Markdown that may live outside the docs home
// when a project names no list of its own.
var DefaultAllowOutsideHome = []string{
	"README.md", "**/README.md", "CHANGELOG.md", "**/CHANGELOG.md", "AGENTS.md", "**/AGENTS.md",
	"CLAUDE.md", "**/CLAUDE.md", "DOSSIER.md", "**/SKILL.md", ".claude/**", ".agents/**",
	".tusker/scratch/**", "**/tests/fixtures/**",
}

// Config is the parsed project docs config with defaults applied.
type Config struct {
	// Present is true when a config file was found; outside-home lint and
	// the baseline apply only then.
	Present bool     `json:"present"`
	Path    string   `json:"path,omitempty"`
	Home    string   `json:"home"`
	Domains []string `json:"domains"`
	// Covers holds each domain's one-line scope: what it covers and what it
	// does not. Domains declared in the plain list form have none.
	Covers           map[string]string `json:"covers,omitempty"`
	Topics           []string          `json:"topics"`
	AllowOutsideHome []string          `json:"allow_outside_home"`
	RawInlineLimitMB int               `json:"raw_inline_limit_mb"`
	Baseline         string            `json:"baseline"`
}

// Shaped reports whether the one-shape rules (domain, topics, the per-kind
// required fields) apply. They need a domain list.
func (c Config) Shaped() bool { return len(c.Domains) > 0 }

// LoadConfig reads .tusker/docs.yaml and fills defaults. A missing file
// yields the defaults with Present false.
func LoadConfig(repoRoot string) (Config, error) {
	cfg := Config{Home: DocsSystemRoot, Topics: DefaultTopics, AllowOutsideHome: DefaultAllowOutsideHome, RawInlineLimitMB: 5, Baseline: ".tusker/docs-baseline.txt"}
	path := filepath.Join(repoRoot, filepath.FromSlash(DocsConfigRelPath))
	data, err := os.ReadFile(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	var raw struct {
		Home             string        `yaml:"home"`
		Domains          []domainEntry `yaml:"domains"`
		Topics           []string      `yaml:"topics"`
		AllowOutsideHome []string      `yaml:"allow_outside_home"`
		RawInlineLimitMB *int          `yaml:"raw_inline_limit_mb"`
		Baseline         string        `yaml:"baseline"`
	}
	if err := yaml.Unmarshal(data, &raw); err != nil {
		return cfg, fmt.Errorf("%s: %w", path, err)
	}
	cfg.Present, cfg.Path = true, path
	if home := strings.Trim(filepath.ToSlash(strings.TrimSpace(raw.Home)), "/"); home != "" && home != DocsSystemRoot {
		return cfg, fmt.Errorf("%s: home %q is not supported; the managed home is %s", path, raw.Home, DocsSystemRoot)
	}
	for _, entry := range raw.Domains {
		domain := strings.TrimSpace(entry.Name)
		if domain == "" {
			continue
		}
		if !domainSlug.MatchString(domain) {
			return cfg, fmt.Errorf("%s: domain %q must be a lowercase slug (it names a folder)", path, domain)
		}
		cfg.Domains = append(cfg.Domains, domain)
		if covers := strings.Join(strings.Fields(entry.Covers), " "); covers != "" {
			if cfg.Covers == nil {
				cfg.Covers = map[string]string{}
			}
			cfg.Covers[domain] = covers
		}
	}
	if topics := cleanList(raw.Topics); len(topics) > 0 {
		cfg.Topics = topics
	}
	if raw.AllowOutsideHome != nil {
		cfg.AllowOutsideHome = cleanList(raw.AllowOutsideHome)
	}
	if raw.RawInlineLimitMB != nil {
		cfg.RawInlineLimitMB = *raw.RawInlineLimitMB
	}
	if baseline := strings.TrimSpace(raw.Baseline); baseline != "" {
		clean := filepath.ToSlash(filepath.Clean(baseline))
		if filepath.IsAbs(baseline) || clean == ".." || strings.HasPrefix(clean, "../") {
			return cfg, fmt.Errorf("%s: baseline %q must be a path inside the repository", path, raw.Baseline)
		}
		cfg.Baseline = clean
	}
	return cfg, nil
}

// domainEntry is one item of the domains list: a plain slug, or a map with
// name and covers (one line: what the domain covers and what it does not).
type domainEntry struct {
	Name   string
	Covers string
}

func (e *domainEntry) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.ScalarNode {
		return node.Decode(&e.Name)
	}
	if node.Kind != yaml.MappingNode {
		return fmt.Errorf("line %d: a domain is a slug or a map with name and covers", node.Line)
	}
	for i := 0; i+1 < len(node.Content); i += 2 {
		key, value := node.Content[i].Value, node.Content[i+1]
		var target *string
		switch key {
		case "name":
			target = &e.Name
		case "covers":
			target = &e.Covers
		default:
			return fmt.Errorf("line %d: unknown domain field %q (want name, covers)", node.Content[i].Line, key)
		}
		if value.Kind != yaml.ScalarNode {
			return fmt.Errorf("line %d: domain %s must be a string", value.Line, key)
		}
		*target = value.Value
	}
	if strings.TrimSpace(e.Name) == "" {
		return fmt.Errorf("line %d: a domain map needs a name", node.Line)
	}
	return nil
}

func cleanList(values []string) []string {
	out := make([]string, 0, len(values))
	for _, value := range values {
		if value = strings.TrimSpace(value); value != "" {
			out = append(out, value)
		}
	}
	return out
}

// DocumentDomain returns the domain a managed path sits in: the first folder
// under the home, or during the transition the folder after home/domains/.
// Files directly in the home have no domain.
func DocumentDomain(path string) string {
	rel, ok := strings.CutPrefix(filepath.ToSlash(path), DocsSystemRoot+"/")
	if !ok {
		return ""
	}
	parts := strings.Split(rel, "/")
	if parts[0] == "domains" && len(parts) > 2 {
		return parts[1]
	}
	if len(parts) > 1 {
		return parts[0]
	}
	return ""
}

// DeclaredDomain is the document's domain field, falling back to its folder.
func DeclaredDomain(doc Document) string {
	if domain := scalar(doc.Raw["domain"]); domain != "" {
		return domain
	}
	return DocumentDomain(doc.Path)
}

// Topics returns the document's declared topics.
func Topics(doc Document) []string { return list(doc.Raw["topics"]) }

// isRawDataPath reports whether a path sits inside an evidence raw folder:
// home/<domain>/evidence/<subject>/... (or the domains/ transition form).
func isRawDataPath(path string) bool {
	_, ok := rawFolderOf(path)
	return ok
}

// rawFolderOf returns the evidence raw folder containing path.
func rawFolderOf(path string) (string, bool) {
	rel, ok := strings.CutPrefix(filepath.ToSlash(path), DocsSystemRoot+"/")
	if !ok {
		return "", false
	}
	parts := strings.Split(rel, "/")
	offset := 0
	if parts[0] == "domains" {
		offset = 1
	}
	// <domain>/evidence/<subject>/<file...>
	if len(parts) < offset+4 || parts[offset+1] != "evidence" {
		return "", false
	}
	return DocsSystemRoot + "/" + strings.Join(parts[:offset+3], "/"), true
}

// isGeneratedMap reports whether a file is a Tusker-generated docs map: it
// opens with the docs-map begin marker.
func isGeneratedMap(path string) bool {
	file, err := os.Open(path)
	if err != nil {
		return false
	}
	defer file.Close()
	head := make([]byte, len(docsMapBeginMarker))
	n, _ := file.Read(head)
	return string(head[:n]) == docsMapBeginMarker
}
