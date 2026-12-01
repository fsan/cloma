// Package template implements cloma's post-create template layer.
//
// A template is a directory (or a .zip of one) whose contents mirror the
// agent user's home directory inside a sandbox. cloma stages the directory in
// the sandbox and start-agent.sh overlays it onto $HOME on every launch, after
// the agent's generated configuration has been written, so the template always
// wins.
//
// Templates are discovered from ~/.cloma/templates/<name> or from any
// directory/zip path passed explicitly. There is deliberately no automatic
// discovery from the workspace: a repository must not be able to inject
// configuration without the user naming it.
package template

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"

	"gopkg.in/yaml.v3"
)

const (
	// ManifestFile is the optional manifest at the root of a template.
	ManifestFile = "template.yaml"

	// maxZipBytes caps the total uncompressed size accepted from a zip.
	maxZipBytes = 256 << 20 // 256 MiB

	// maxZipEntries caps the number of entries accepted from a zip.
	maxZipEntries = 50000
)

// ErrNotFound is returned when a template spec cannot be resolved.
var ErrNotFound = errors.New("template not found")

// namePattern is the accepted form of a registry template name. It
// deliberately excludes path separators and "..".
var namePattern = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._-]*$`)

// Manifest describes a template. It is optional: a template without one is
// still valid, with the name derived from its directory.
type Manifest struct {
	// Name is the template's display name. Defaults to the directory name.
	Name string `yaml:"name,omitempty"`

	// Description is a short human-readable summary.
	Description string `yaml:"description,omitempty"`

	// Version is an optional free-form version marker.
	Version string `yaml:"version,omitempty"`

	// Agents restricts which code agents the template may be used with.
	// Empty means "any agent".
	Agents []string `yaml:"agents,omitempty"`
}

// Template is a resolved template ready to be staged or inspected.
type Template struct {
	Manifest

	// Root is the local directory holding the payload (a mirror of the
	// sandbox agent home).
	Root string

	// Source is the spec the template was resolved from.
	Source string

	// Registry reports whether the template lives in ~/.cloma/templates.
	Registry bool

	// Hash is a deterministic content hash of the payload.
	Hash string

	// tempDir is set when Root is a temporary extraction of a zip; Cleanup
	// removes it.
	tempDir string
}

// Cleanup removes any temporary directory created while resolving a zip.
func (t *Template) Cleanup() {
	if t != nil && t.tempDir != "" {
		os.RemoveAll(t.tempDir)
	}
}

// TemplatesDir returns the directory that holds named templates:
// ~/.cloma/templates.
func TemplatesDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	return filepath.Join(home, ".cloma", "templates")
}

// RegistryPath returns the registry directory for a named template.
func RegistryPath(name string) (string, error) {
	if !ValidName(name) {
		return "", fmt.Errorf("invalid template name %q: use letters, digits, '.', '_' or '-' (no path separators)", name)
	}
	return filepath.Join(TemplatesDir(), name), nil
}

// ValidName reports whether name is a safe registry template name.
func ValidName(name string) bool {
	return namePattern.MatchString(name) && !strings.Contains(name, "..")
}

// Resolve finds a template from a spec. The spec is, in order:
//
//   - a path (contains a separator, starts with "." or "~", or exists on disk);
//   - a name in ~/.cloma/templates/<name>.
//
// A directory is used as-is; a .zip is extracted to a temporary directory
// (remove it with Cleanup). The caller must call Cleanup if it is non-nil.
func Resolve(spec string) (*Template, error) {
	spec = strings.TrimSpace(spec)
	if spec == "" {
		return nil, fmt.Errorf("empty template spec")
	}

	looksLikePath := strings.ContainsAny(spec, `/\`) || strings.HasPrefix(spec, ".") || strings.HasPrefix(spec, "~")
	expanded := expandHome(spec)

	var (
		root        string
		source      string
		defaultName string
		registry    bool
		tempDir     string
	)

	if info, err := os.Stat(expanded); err == nil {
		abs, absErr := filepath.Abs(expanded)
		if absErr == nil {
			expanded = abs
		}
		if info.IsDir() {
			root = expanded
			defaultName = filepath.Base(expanded)
		} else {
			extracted, err := extractZipToTemp(expanded)
			if err != nil {
				return nil, err
			}
			root, tempDir = extracted, extracted
			// Name a zip after its filename, not the temporary extraction.
			defaultName = strings.TrimSuffix(filepath.Base(expanded), filepath.Ext(expanded))
		}
		source = expanded
	} else if !looksLikePath {
		dir, err := RegistryPath(spec)
		if err != nil {
			return nil, err
		}
		info, statErr := os.Stat(dir)
		if statErr != nil || !info.IsDir() {
			return nil, fmt.Errorf("%w: %q (looked in %s and on disk)", ErrNotFound, spec, TemplatesDir())
		}
		root = dir
		source = dir
		defaultName = filepath.Base(dir)
		registry = true
	} else {
		if !os.IsNotExist(err) {
			return nil, fmt.Errorf("failed to read template %q: %w", spec, err)
		}
		return nil, fmt.Errorf("%w: %q", ErrNotFound, spec)
	}

	t := &Template{
		Root:     root,
		Source:   source,
		Registry: registry,
		tempDir:  tempDir,
	}

	manifest, err := readManifest(root)
	if err != nil {
		t.Cleanup()
		return nil, err
	}
	t.Manifest = manifest
	// A registry template is addressed by its registry name (the directory
	// under ~/.cloma/templates), which is also what `cloma template rm` and
	// `--template` accept. Let that win over a manifest `name`, which would
	// otherwise make an import under a different alias display the old name.
	if registry {
		t.Name = filepath.Base(root)
	} else if t.Name == "" {
		t.Name = defaultName
	}

	hash, err := HashDir(root)
	if err != nil {
		t.Cleanup()
		return nil, err
	}
	t.Hash = hash

	return t, nil
}

// List returns all templates in the registry, sorted by name. Unreadable or
// invalid entries are skipped.
func List() ([]*Template, error) {
	entries, err := os.ReadDir(TemplatesDir())
	if err != nil {
		if os.IsNotExist(err) {
			return nil, nil
		}
		return nil, fmt.Errorf("failed to read templates directory: %w", err)
	}

	var out []*Template
	for _, entry := range entries {
		if !entry.IsDir() || !ValidName(entry.Name()) {
			continue
		}
		t, err := Resolve(entry.Name())
		if err != nil {
			continue
		}
		out = append(out, t)
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })
	return out, nil
}

// SupportsAgent reports whether the template permits the given agent. A
// template with no agent list supports every agent.
func (t *Template) SupportsAgent(agent string) bool {
	if len(t.Agents) == 0 {
		return true
	}
	for _, a := range t.Agents {
		if strings.EqualFold(strings.TrimSpace(a), agent) {
			return true
		}
	}
	return false
}

// HashDir computes a deterministic SHA-256 over a directory tree. Paths are
// relative and slash-separated, file modes are included, and entries are
// walked in lexical order so the hash is stable across hosts.
func HashDir(root string) (string, error) {
	h := sha256.New()
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if skipEntry(rel, d) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			fmt.Fprintf(h, "d %s\n", rel)
			return nil
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			// Symlinks and special files are never staged.
			return nil
		}
		fmt.Fprintf(h, "f %s %o %d\n", rel, info.Mode().Perm(), info.Size())
		f, err := os.Open(path)
		if err != nil {
			return err
		}
		defer f.Close()
		if _, err := io.Copy(h, f); err != nil {
			return err
		}
		return nil
	})
	if err != nil {
		return "", fmt.Errorf("failed to hash template %s: %w", root, err)
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// Files returns the payload files (relative, slash-separated) in the
// template, excluding the manifest and ignored entries.
func (t *Template) Files() ([]string, error) {
	var files []string
	err := filepath.WalkDir(t.Root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(t.Root, path)
		if err != nil {
			return err
		}
		if rel == "." {
			return nil
		}
		rel = filepath.ToSlash(rel)
		if skipEntry(rel, d) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if !d.IsDir() {
			files = append(files, rel)
		}
		return nil
	})
	if err != nil {
		return nil, fmt.Errorf("failed to list template files: %w", err)
	}
	sort.Strings(files)
	return files, nil
}

// skipEntry reports whether a path relative to the template root should be
// ignored entirely.
func skipEntry(rel string, d fs.DirEntry) bool {
	base := filepath.Base(rel)
	if rel == ManifestFile {
		return true
	}
	if base == ".git" || base == ".DS_Store" {
		return true
	}
	// Never let a template manage cloma's own staging area.
	if rel == ".cloma" || strings.HasPrefix(rel, ".cloma/") {
		return true
	}
	if d.Type()&os.ModeSymlink != 0 {
		return true
	}
	return false
}

// readManifest parses template.yaml when present. A missing manifest is not an
// error.
func readManifest(root string) (Manifest, error) {
	var m Manifest
	path := filepath.Join(root, ManifestFile)
	data, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return m, nil
		}
		return m, fmt.Errorf("failed to read template manifest: %w", err)
	}
	if err := yaml.Unmarshal(data, &m); err != nil {
		return m, fmt.Errorf("invalid %s: %w", ManifestFile, err)
	}
	return m, nil
}

// expandHome expands a leading ~ to the user's home directory.
func expandHome(path string) string {
	if path == "~" {
		if home, err := os.UserHomeDir(); err == nil {
			return home
		}
	}
	if strings.HasPrefix(path, "~/") {
		if home, err := os.UserHomeDir(); err == nil {
			return filepath.Join(home, path[2:])
		}
	}
	return path
}
