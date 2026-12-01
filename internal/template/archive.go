package template

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
)

// WriteTarGz writes the template payload as a gzip-compressed tar stream. The
// manifest, .git, .DS_Store, symlinks, and special files are excluded; paths
// are relative to the template root so the stream can be extracted directly
// into the agent home.
func (t *Template) WriteTarGz(w io.Writer) error {
	files, err := t.Files()
	if err != nil {
		return err
	}

	gz := gzip.NewWriter(w)
	tw := tar.NewWriter(gz)

	// Emit the parent directories of each payload file before the file itself.
	seenDirs := map[string]bool{}
	addDir := func(rel string) error {
		rel = strings.TrimSuffix(filepath.ToSlash(rel), "/")
		if rel == "" || rel == "." || seenDirs[rel] {
			return nil
		}
		for _, parent := range parentDirs(rel) {
			if seenDirs[parent] {
				continue
			}
			seenDirs[parent] = true
			if err := tw.WriteHeader(&tar.Header{
				Typeflag: tar.TypeDir,
				Name:     parent + "/",
				Mode:     0755,
			}); err != nil {
				return err
			}
		}
		seenDirs[rel] = true
		return tw.WriteHeader(&tar.Header{
			Typeflag: tar.TypeDir,
			Name:     rel + "/",
			Mode:     0755,
		})
	}

	for _, rel := range files {
		if err := addDir(path.Dir(rel)); err != nil {
			return err
		}
		info, err := os.Stat(filepath.Join(t.Root, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("failed to stat template file %s: %w", rel, err)
		}
		if !info.Mode().IsRegular() {
			continue
		}
		mode := sanitizeMode(info.Mode())
		if mode == 0 {
			mode = 0644
		}
		hdr := &tar.Header{
			Typeflag: tar.TypeReg,
			Name:     rel,
			Mode:     int64(mode),
			Size:     info.Size(),
			ModTime:  info.ModTime(),
		}
		if err := tw.WriteHeader(hdr); err != nil {
			return err
		}
		f, err := os.Open(filepath.Join(t.Root, filepath.FromSlash(rel)))
		if err != nil {
			return fmt.Errorf("failed to open template file %s: %w", rel, err)
		}
		_, copyErr := io.Copy(tw, f)
		closeErr := f.Close()
		if copyErr != nil {
			return copyErr
		}
		if closeErr != nil {
			return closeErr
		}
	}

	if err := tw.Close(); err != nil {
		return err
	}
	return gz.Close()
}

// ExtractOptions controls tar/zip extraction.
type ExtractOptions struct {
	// DenySecrets skips credential-like paths. It is enabled for template
	// export and disabled for importing a user-supplied archive.
	DenySecrets bool
}

// ExtractTarGz unpacks a gzip-compressed tar stream into dest. It rejects
// absolute paths and "..", never follows symlinks, and returns the written and
// skipped relative paths.
func ExtractTarGz(r io.Reader, dest string, opts ExtractOptions) (written, skipped []string, err error) {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return nil, nil, fmt.Errorf("not a gzip archive: %w", err)
	}
	defer gz.Close()

	if err := os.MkdirAll(dest, 0755); err != nil {
		return nil, nil, err
	}

	tr := tar.NewReader(gz)
	for {
		hdr, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return written, skipped, fmt.Errorf("invalid tar archive: %w", err)
		}

		rel, err := safeRelativePath(hdr.Name)
		if err != nil {
			return written, skipped, err
		}
		if rel == "" || rel == "." {
			continue
		}

		switch hdr.Typeflag {
		case tar.TypeDir:
			if opts.DenySecrets && Denied(rel) {
				skipped = append(skipped, rel)
				continue
			}
			if err := os.MkdirAll(filepath.Join(dest, filepath.FromSlash(rel)), 0755); err != nil {
				return written, skipped, err
			}
		case tar.TypeReg:
			if opts.DenySecrets && Denied(rel) {
				skipped = append(skipped, rel)
				continue
			}
			if err := writeExtractedFile(dest, rel, tr, sanitizeMode(hdr.FileInfo().Mode())); err != nil {
				return written, skipped, err
			}
			written = append(written, rel)
		default:
			// Symlinks, devices, and other special entries are ignored: a
			// template must not be able to point outside the agent home.
			skipped = append(skipped, rel)
		}
	}

	sort.Strings(written)
	sort.Strings(skipped)
	return written, skipped, nil
}

// UnpackZip extracts a .zip into dest with the same path-safety rules as
// ExtractTarGz. Entry names are validated before anything is written.
func UnpackZip(zipPath, dest string) error {
	zr, err := zip.OpenReader(zipPath)
	if err != nil {
		return fmt.Errorf("failed to open zip %s: %w", zipPath, err)
	}
	defer zr.Close()

	if len(zr.File) > maxZipEntries {
		return fmt.Errorf("zip %s has %d entries (limit %d)", zipPath, len(zr.File), maxZipEntries)
	}

	var total int64
	for _, f := range zr.File {
		name := strings.ReplaceAll(f.Name, `\`, "/")
		rel, err := safeRelativePath(name)
		if err != nil {
			return fmt.Errorf("zip %s: %w", zipPath, err)
		}
		if rel == "" || rel == "." {
			continue
		}

		mode := f.Mode()
		if mode&os.ModeSymlink != 0 || !(mode.IsDir() || mode.IsRegular()) {
			return fmt.Errorf("zip %s: unsupported entry %q (only regular files and directories are allowed)", zipPath, f.Name)
		}

		total += int64(f.UncompressedSize64)
		if total > maxZipBytes {
			return fmt.Errorf("zip %s exceeds the %d MiB uncompressed limit", zipPath, maxZipBytes>>20)
		}

		target := filepath.Join(dest, filepath.FromSlash(rel))
		if mode.IsDir() {
			if err := os.MkdirAll(target, 0755); err != nil {
				return err
			}
			continue
		}

		rc, err := f.Open()
		if err != nil {
			return fmt.Errorf("failed to read zip entry %q: %w", f.Name, err)
		}
		err = writeExtractedFile(dest, rel, rc, sanitizeMode(mode))
		rc.Close()
		if err != nil {
			return err
		}
	}

	return nil
}

// CopyDir copies a template tree into dst, preserving permission bits and
// skipping the same entries WriteTarGz ignores (manifest, .git, symlinks).
func CopyDir(src, dst string) error {
	return filepath.WalkDir(src, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		rel, err := filepath.Rel(src, p)
		if err != nil {
			return err
		}
		if rel == "." {
			return os.MkdirAll(dst, 0755)
		}
		rel = filepath.ToSlash(rel)
		// The manifest is part of a template's definition, so CopyDir keeps
		// it even though staging (WriteTarGz) omits it from the payload.
		if rel != ManifestFile && skipEntry(rel, d) {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		target := filepath.Join(dst, filepath.FromSlash(rel))
		if d.IsDir() {
			return os.MkdirAll(target, 0755)
		}
		info, err := d.Info()
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() {
			return nil
		}
		mode := sanitizeMode(info.Mode())
		if mode == 0 {
			mode = 0644
		}
		in, err := os.Open(p)
		if err != nil {
			return err
		}
		err = writeExtractedFile(dst, rel, in, mode)
		closeErr := in.Close()
		if err != nil {
			return err
		}
		return closeErr
	})
}

// extractZipToTemp unpacks a zip into a fresh temporary directory.
func extractZipToTemp(zipPath string) (string, error) {
	tmp, err := os.MkdirTemp("", "cloma-template-*")
	if err != nil {
		return "", fmt.Errorf("failed to create temporary directory: %w", err)
	}
	if err := UnpackZip(zipPath, tmp); err != nil {
		os.RemoveAll(tmp)
		return "", err
	}
	return tmp, nil
}

// writeExtractedFile writes one regular file beneath dest, creating parents.
func writeExtractedFile(dest, rel string, r io.Reader, mode os.FileMode) error {
	if mode == 0 {
		mode = 0644
	}
	target := filepath.Join(dest, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(target), 0755); err != nil {
		return err
	}
	f, err := os.OpenFile(target, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, mode)
	if err != nil {
		return fmt.Errorf("failed to create %s: %w", rel, err)
	}
	_, copyErr := io.Copy(f, r)
	closeErr := f.Close()
	if copyErr != nil {
		return fmt.Errorf("failed to write %s: %w", rel, copyErr)
	}
	if closeErr != nil {
		return fmt.Errorf("failed to write %s: %w", rel, closeErr)
	}
	return nil
}

// safeRelativePath validates an archive entry name and returns a cleaned,
// slash-separated relative path. Absolute paths, drive letters, and any ".."
// segment are rejected.
func safeRelativePath(name string) (string, error) {
	name = strings.ReplaceAll(name, `\`, "/")
	name = strings.TrimPrefix(name, "./")
	if name == "" {
		return "", nil
	}
	if strings.HasPrefix(name, "/") || path.IsAbs(name) {
		return "", fmt.Errorf("archive entry %q has an absolute path", name)
	}
	// Reject a Windows drive prefix such as C:/.
	if len(name) >= 2 && name[1] == ':' {
		return "", fmt.Errorf("archive entry %q has a drive prefix", name)
	}
	clean := path.Clean(name)
	if clean == ".." || strings.HasPrefix(clean, "../") {
		return "", fmt.Errorf("archive entry %q escapes the template root", name)
	}
	return clean, nil
}

// sanitizeMode keeps permission bits and drops setuid/setgid/sticky.
func sanitizeMode(mode os.FileMode) os.FileMode {
	return mode.Perm() & 0777
}

// parentDirs returns the ancestors of a slash-separated path, outermost first.
func parentDirs(rel string) []string {
	var dirs []string
	for {
		parent := path.Dir(rel)
		if parent == "." || parent == "/" || parent == rel {
			break
		}
		dirs = append([]string{parent}, dirs...)
		rel = parent
	}
	return dirs
}
