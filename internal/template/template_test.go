package template

import (
	"archive/zip"
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// makeTemplate creates a template directory with the given files.
func makeTemplate(t *testing.T, files map[string]string) string {
	t.Helper()
	dir := t.TempDir()
	for rel, content := range files {
		path := filepath.Join(dir, filepath.FromSlash(rel))
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	return dir
}

func TestResolveRegistry(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := filepath.Join(home, ".cloma", "templates", "my-claude")
	if err := os.MkdirAll(filepath.Join(root, ".claude"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ".claude", "settings.json"), []byte("{}"), 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), []byte("name: my-claude\ndescription: test\nagents: [claude]\n"), 0644); err != nil {
		t.Fatal(err)
	}

	tpl, err := Resolve("my-claude")
	if err != nil {
		t.Fatal(err)
	}
	if !tpl.Registry {
		t.Error("expected registry template")
	}
	if tpl.Name != "my-claude" || tpl.Description != "test" {
		t.Errorf("unexpected manifest: %+v", tpl.Manifest)
	}
	if !tpl.SupportsAgent("claude") || tpl.SupportsAgent("pi") {
		t.Error("agent gating is wrong")
	}
	if tpl.Hash == "" {
		t.Error("hash is empty")
	}
	if tpl.Source != root {
		t.Errorf("Source = %q, want %q", tpl.Source, root)
	}
}

func TestResolveRegistryNameWinsOverManifest(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)

	root := filepath.Join(home, ".cloma", "templates", "alias-1")
	if err := os.MkdirAll(root, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(root, ManifestFile), []byte("name: original\ndescription: d\n"), 0644); err != nil {
		t.Fatal(err)
	}

	tpl, err := Resolve("alias-1")
	if err != nil {
		t.Fatal(err)
	}
	if tpl.Name != "alias-1" {
		t.Errorf("Name = %q, want the registry name %q", tpl.Name, "alias-1")
	}
	if tpl.Description != "d" {
		t.Errorf("manifest description was not kept: %+v", tpl.Manifest)
	}
}

func TestResolveDirAndZip(t *testing.T) {
	dir := makeTemplate(t, map[string]string{".claude/CLAUDE.md": "hi"})
	tpl, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	if tpl.Root != dir || tpl.Registry {
		t.Errorf("unexpected template: %+v", tpl)
	}

	zipPath := filepath.Join(t.TempDir(), "t.zip")
	writeZipFile(t, zipPath, map[string]string{".claude/CLAUDE.md": "hi"})
	zt, err := Resolve(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	defer zt.Cleanup()
	if zt.Root == zipPath {
		t.Error("zip should be extracted to a temp dir")
	}
	if zt.Name != "t" {
		t.Errorf("zip template name = %q, want %q (zip filename without extension)", zt.Name, "t")
	}
	if zt.Source != zipPath {
		t.Errorf("zip template Source = %q, want the zip path %q", zt.Source, zipPath)
	}
	if _, err := os.Stat(filepath.Join(zt.Root, ".claude", "CLAUDE.md")); err != nil {
		t.Errorf("zip payload missing: %v", err)
	}
	zt.Cleanup()
	if _, err := os.Stat(zt.Root); !os.IsNotExist(err) {
		t.Error("Cleanup did not remove the temporary extraction")
	}
}

func TestResolveNotFound(t *testing.T) {
	t.Setenv("HOME", t.TempDir())
	if _, err := Resolve("does-not-exist"); err == nil {
		t.Fatal("expected an error")
	}
}

func TestUnpackZipRejectsTraversal(t *testing.T) {
	for _, name := range []string{"../evil.txt", "/abs.txt", `..\evil.txt`} {
		t.Run(name, func(t *testing.T) {
			zipPath := filepath.Join(t.TempDir(), "bad.zip")
			writeZipFile(t, zipPath, map[string]string{name: "x"})
			dest := t.TempDir()
			if err := UnpackZip(zipPath, dest); err == nil {
				t.Fatalf("expected UnpackZip to reject %q", name)
			}
			outside := filepath.Join(filepath.Dir(dest), "evil.txt")
			if _, err := os.Stat(outside); err == nil {
				t.Fatalf("zip wrote outside the destination: %s", outside)
			}
		})
	}
}

func TestUnpackZipRejectsSymlink(t *testing.T) {
	zipPath := filepath.Join(t.TempDir(), "link.zip")
	f, err := os.Create(zipPath)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	hdr := &zip.FileHeader{Name: "link"}
	hdr.SetMode(os.ModeSymlink | 0777)
	if _, err := zw.CreateHeader(hdr); err != nil {
		t.Fatal(err)
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
	if err := UnpackZip(zipPath, t.TempDir()); err == nil {
		t.Fatal("expected symlink entries to be rejected")
	}
}

func TestTarRoundTrip(t *testing.T) {
	dir := makeTemplate(t, map[string]string{
		".claude/CLAUDE.md":       "hello",
		".claude/skills/skill.md": "skill",
	})
	// An executable hook must keep its mode.
	hook := filepath.Join(dir, ".claude", "hooks", "run.sh")
	if err := os.MkdirAll(filepath.Dir(hook), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(hook, []byte("#!/bin/sh\n"), 0755); err != nil {
		t.Fatal(err)
	}
	// The manifest is definition metadata, not payload.
	if err := os.WriteFile(filepath.Join(dir, ManifestFile), []byte("name: t\n"), 0644); err != nil {
		t.Fatal(err)
	}

	tpl, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tpl.WriteTarGz(&buf); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	written, _, err := ExtractTarGz(&buf, dest, ExtractOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(written) != 3 {
		t.Fatalf("written = %v, want 3 files", written)
	}
	if _, err := os.Stat(filepath.Join(dest, ManifestFile)); !os.IsNotExist(err) {
		t.Error("manifest should not be staged")
	}
	info, err := os.Stat(filepath.Join(dest, ".claude", "hooks", "run.sh"))
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm()&0100 == 0 {
		t.Errorf("exec bit lost: %v", info.Mode())
	}
}

func TestExtractTarGzDeniesSecrets(t *testing.T) {
	dir := makeTemplate(t, map[string]string{
		".claude/settings.json":          "{}",
		".claude/.credentials.json":      "secret",
		".claude/skills/thing/SKILL.md":  "ok",
		".pi/agent/auth.json":            "token",
		".claude/projects/session.jsonl": "transcript",
	})
	tpl, err := Resolve(dir)
	if err != nil {
		t.Fatal(err)
	}
	var buf bytes.Buffer
	if err := tpl.WriteTarGz(&buf); err != nil {
		t.Fatal(err)
	}

	dest := t.TempDir()
	written, skipped, err := ExtractTarGz(&buf, dest, ExtractOptions{DenySecrets: true})
	if err != nil {
		t.Fatal(err)
	}
	for _, denied := range []string{".claude/.credentials.json", ".pi/agent/auth.json", ".claude/projects/session.jsonl"} {
		if _, err := os.Stat(filepath.Join(dest, filepath.FromSlash(denied))); !os.IsNotExist(err) {
			t.Errorf("%s should have been denied", denied)
		}
		if !containsPath(skipped, denied) {
			t.Errorf("skipped list missing %s: %v", denied, skipped)
		}
	}
	if !containsPath(written, ".claude/settings.json") {
		t.Errorf("settings.json should be exported: %v", written)
	}
}

func TestCopyDirKeepsManifest(t *testing.T) {
	src := makeTemplate(t, map[string]string{
		ManifestFile:            "name: x\n",
		".claude/settings.json": "{}",
	})
	dst := filepath.Join(t.TempDir(), "dest")
	if err := CopyDir(src, dst); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dst, ManifestFile)); err != nil {
		t.Errorf("manifest not copied: %v", err)
	}
	if _, err := os.Stat(filepath.Join(dst, ".claude", "settings.json")); err != nil {
		t.Errorf("payload not copied: %v", err)
	}
}

func TestDenied(t *testing.T) {
	denied := []string{
		".claude/.credentials.json",
		".claude/statsig/x.json",
		".claude/projects/a.jsonl",
		".openclaw/gateway-token",
		".pi/agent/auth.json",
		".ssh/id_ed25519",
		".claude/skills/node_modules/x.js",
	}
	allowed := []string{
		".claude/settings.json",
		".claude/CLAUDE.md",
		".claude/skills/review/SKILL.md",
		".pi/agent/settings.json",
	}
	for _, p := range denied {
		if !Denied(p) {
			t.Errorf("Denied(%q) = false, want true", p)
		}
	}
	for _, p := range allowed {
		if Denied(p) {
			t.Errorf("Denied(%q) = true, want false", p)
		}
	}
}

func TestExportPaths(t *testing.T) {
	got, err := ExportPaths("claude", []string{"~/.claude/skills", ".claude"})
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != ".claude,~/.claude/skills" {
		t.Errorf("ExportPaths = %v", got)
	}
	if _, err := ExportPaths("unknown", nil); err == nil {
		t.Error("expected an error for an agent with no defaults")
	}
}

func TestHashChangesWithContent(t *testing.T) {
	dir := makeTemplate(t, map[string]string{"a.txt": "one"})
	h1, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("two"), 0644); err != nil {
		t.Fatal(err)
	}
	h2, err := HashDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	if h1 == h2 {
		t.Error("hash did not change")
	}
}

func writeZipFile(t *testing.T, path string, entries map[string]string) {
	t.Helper()
	f, err := os.Create(path)
	if err != nil {
		t.Fatal(err)
	}
	zw := zip.NewWriter(f)
	for name, content := range entries {
		w, err := zw.Create(name)
		if err != nil {
			t.Fatal(err)
		}
		if _, err := w.Write([]byte(content)); err != nil {
			t.Fatal(err)
		}
	}
	if err := zw.Close(); err != nil {
		t.Fatal(err)
	}
	if err := f.Close(); err != nil {
		t.Fatal(err)
	}
}

func containsPath(paths []string, want string) bool {
	for _, p := range paths {
		if p == want {
			return true
		}
	}
	return false
}
