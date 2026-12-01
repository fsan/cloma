package template

import (
	"fmt"
	"path"
	"sort"
	"strings"
)

// defaultExportPaths maps an agent to the config directories that are
// meaningful in a template. Export uses these when the user passes no
// --path flags. The deny list below is applied on top of them.
var defaultExportPaths = map[string][]string{
	"claude":   {".claude"},
	"grok":     {".grok"},
	"kimi":     {".kimi-code"},
	"openclaw": {".openclaw"},
	"junie":    {".junie"},
	"pi":       {".pi"},
	"dsh":      {".dsh"},
}

// deniedSegments are directory names that are never exported. They hold
// caches, session state, and transcripts rather than reusable configuration.
var deniedSegments = []string{
	"cache",
	".cache",
	"logs",
	"node_modules",
	"statsig",
	"projects",
	"todos",
	"shell-snapshots",
	"file-history",
	"sessions",
	"debug",
	".ssh",
}

// deniedGlobs match a single path component (case-insensitive). The list is
// deliberately over-inclusive: a false positive costs a manual --path, while
// a false negative leaks a credential into a shared template.
var deniedGlobs = []string{
	"*.credentials.json",
	"*credential*",
	"*token*",
	"*secret*",
	"auth.json",
	"*.key",
	"*.pem",
	".env",
	".env.*",
	"id_rsa*",
	"id_ed25519*",
	"history.jsonl",
	"*.log",
}

// ExportPaths returns the in-sandbox paths to archive for an agent. With no
// agent-specific defaults and no extras, it returns an error so export never
// silently produces an empty template.
func ExportPaths(agent string, extra []string) ([]string, error) {
	paths := append([]string{}, defaultExportPaths[strings.ToLower(strings.TrimSpace(agent))]...)
	for _, p := range extra {
		p = strings.TrimSpace(p)
		if p != "" {
			paths = append(paths, p)
		}
	}
	if len(paths) == 0 {
		return nil, fmt.Errorf("no export paths for agent %q; pass at least one --path (for example --path ~/.claude)", agent)
	}

	seen := map[string]bool{}
	unique := paths[:0]
	for _, p := range paths {
		p = strings.TrimSuffix(p, "/")
		if p == "" || seen[p] {
			continue
		}
		seen[p] = true
		unique = append(unique, p)
	}
	sort.Strings(unique)
	return unique, nil
}

// Denied reports whether a path relative to the agent home is secret or
// noise and must not be exported.
func Denied(rel string) bool {
	rel = strings.ToLower(path.Clean(strings.TrimPrefix(strings.ReplaceAll(rel, `\`, "/"), "/")))
	if rel == "" || rel == "." {
		return false
	}
	if path.IsAbs(rel) || rel == ".." || strings.HasPrefix(rel, "../") {
		return true
	}

	for _, segment := range strings.Split(rel, "/") {
		for _, pattern := range deniedSegments {
			if ok, _ := path.Match(pattern, segment); ok {
				return true
			}
		}
	}

	base := path.Base(rel)
	for _, pattern := range deniedGlobs {
		if ok, _ := path.Match(pattern, base); ok {
			return true
		}
	}
	return false
}
