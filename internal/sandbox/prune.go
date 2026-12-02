package sandbox

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"sort"
	"strings"
	"syscall"
	"time"

	"github.com/fsan/cloma/internal/workspace"
)

// DanglingKind identifies the category of leftover data reported by
// ScanDangling. Each category lives in a different cloma-managed location and
// is cleaned up with a different safety check.
type DanglingKind string

const (
	// DanglingRegistry is a sandbox metadata file (~/.cloma/sandboxes/<name>)
	// whose sandbox no longer exists in the sandbox CLI's list.
	DanglingRegistry DanglingKind = "registry"

	// DanglingWorkspace is a scratch workspace under ~/.cloma/workspaces that
	// no live sandbox references. cloma creates these for runs without an
	// explicit --workspace.
	DanglingWorkspace DanglingKind = "workspace"

	// DanglingTmpfs is a --tempfs workspace (a real tmpfs mount under
	// ~/.cloma/tmpfs or the /tmp/cloma-* fallback directory) left behind after
	// its sandbox was removed.
	DanglingTmpfs DanglingKind = "tmpfs"

	// DanglingCapture is a completed or failed network capture under
	// ~/.cloma/net/captures. Active captures are skipped.
	DanglingCapture DanglingKind = "capture"

	// DanglingVM is leftover Docker Desktop sandbox VM state under
	// ~/.docker/sandboxes/vm/<name> for a sandbox that no longer exists and
	// which cloma's registry or a cloma tombstone proves was cloma-owned.
	DanglingVM DanglingKind = "vm"

	// DanglingVMUnverified is a cloma-prefixed VM directory with no cloma
	// ownership record. It is reported so its disk usage is visible, but it is
	// never deleted: the name prefix alone is not proof of ownership.
	DanglingVMUnverified DanglingKind = "vm-unverified"
)

// danglingKindOrder controls the order categories are reported in.
var danglingKindOrder = []DanglingKind{
	DanglingRegistry,
	DanglingWorkspace,
	DanglingTmpfs,
	DanglingCapture,
	DanglingVM,
	DanglingVMUnverified,
}

type danglingKindInfo struct {
	Label       string
	Description string
}

var danglingKindInfoByKind = map[DanglingKind]danglingKindInfo{
	DanglingRegistry: {
		Label:       "Sandbox metadata",
		Description: "Registry entries for sandboxes that no longer exist",
	},
	DanglingWorkspace: {
		Label:       "Scratch workspaces",
		Description: "Workspaces under ~/.cloma/workspaces that no sandbox uses",
	},
	DanglingTmpfs: {
		Label:       "Ephemeral workspaces",
		Description: "tmpfs mounts and /tmp fallback folders left behind by --tempfs",
	},
	DanglingCapture: {
		Label:       "Network captures",
		Description: "pcap files and capture metadata under ~/.cloma/net/captures",
	},
	DanglingVM: {
		Label:       "Cloma VM state",
		Description: "Docker sandbox VM directories proven cloma-owned by a registry entry or tombstone",
	},
	DanglingVMUnverified: {
		Label:       "Unverified VM state",
		Description: "cloma-prefixed Docker VM directories with no cloma ownership record; never deleted",
	},
}

// ValidDanglingKind reports whether kind is a known category.
func ValidDanglingKind(kind DanglingKind) bool {
	_, ok := danglingKindInfoByKind[kind]
	return ok
}

// CleanableDanglingKind reports whether prune may delete this category.
func CleanableDanglingKind(kind DanglingKind) bool {
	return ValidDanglingKind(kind) && kind != DanglingVMUnverified
}

// DanglingItem is one leftover file, directory, or mount point.
type DanglingItem struct {
	Kind      DanglingKind `json:"kind"`
	Name      string       `json:"name"`
	Path      string       `json:"path"`
	Paths     []string     `json:"paths,omitempty"` // additional files removed with this item
	SizeBytes int64        `json:"size_bytes"`      // allocated disk bytes, not logical length
	Files     int64        `json:"files"`
	Modified  time.Time    `json:"modified,omitempty"`
	Mounted   bool         `json:"mounted,omitempty"`
	Reason    string       `json:"reason,omitempty"`

	// Verified reports whether cloma has evidence that it owns this item.
	// Docker VM directories require a registry entry or tombstone; all other
	// categories live inside cloma's own state directories.
	Verified bool `json:"verified"`
	// Evidence describes the ownership proof for a VM directory.
	Evidence string `json:"evidence,omitempty"`
}

// DanglingCategory summarizes one category.
type DanglingCategory struct {
	Kind        DanglingKind `json:"kind"`
	Label       string       `json:"label"`
	Description string       `json:"description"`
	Count       int          `json:"count"`
	SizeBytes   int64        `json:"size_bytes"`
	Cleanable   bool         `json:"cleanable"`
}

// DanglingReport is the result of scanning for leftover data.
type DanglingReport struct {
	Items            []DanglingItem     `json:"items"`
	Categories       []DanglingCategory `json:"categories"`
	TotalSizeBytes   int64              `json:"total_size_bytes"`
	ReclaimableBytes int64              `json:"reclaimable_bytes"`
	UnverifiedBytes  int64              `json:"unverified_bytes"`
	LiveSandboxes    []string           `json:"live_sandboxes"`
	Warnings         []string           `json:"warnings,omitempty"`
	OlderThanSeconds int64              `json:"older_than_seconds,omitempty"`
	ScannedAt        time.Time          `json:"scanned_at"`
}

// DanglingOptions narrows a scan. OlderThan > 0 keeps only items whose newest
// modification time is older than that duration, which implements a retention
// policy for scratch workspaces and stale metadata.
type DanglingOptions struct {
	OlderThan time.Duration
}

// DanglingError records a cleanup failure for one item.
type DanglingError struct {
	Kind  DanglingKind `json:"kind"`
	Path  string       `json:"path"`
	Error string       `json:"error"`
}

// CleanResult is the outcome of a cleanup run.
type CleanResult struct {
	Removed      []DanglingItem  `json:"removed"`
	Errors       []DanglingError `json:"errors,omitempty"`
	RemovedCount int             `json:"removed_count"`
	FreedBytes   int64           `json:"freed_bytes"`
}

// ParseDanglingKinds converts user-facing category names into typed kinds,
// de-duplicating while preserving danglingKindOrder. Only cleanable categories
// are accepted: unverified VM state is informational and can never be selected
// for deletion.
func ParseDanglingKinds(values []string) ([]DanglingKind, error) {
	wanted := make(map[DanglingKind]bool, len(values))
	for _, v := range values {
		kind := DanglingKind(strings.ToLower(strings.TrimSpace(v)))
		switch kind {
		case "captures":
			kind = DanglingCapture
		case "workspaces":
			kind = DanglingWorkspace
		}
		if !ValidDanglingKind(kind) {
			return nil, fmt.Errorf("unknown leftover category %q (want one of: registry, workspace, tmpfs, capture, vm)", v)
		}
		if !CleanableDanglingKind(kind) {
			return nil, fmt.Errorf("category %q is informational and cannot be cleaned", v)
		}
		wanted[kind] = true
	}
	var out []DanglingKind
	for _, kind := range danglingKindOrder {
		if wanted[kind] {
			out = append(out, kind)
		}
	}
	return out, nil
}

// AllDanglingKinds returns every cleanable category in display order.
// Unverified VM state is deliberately excluded so `--all` can never delete it.
func AllDanglingKinds() []DanglingKind {
	var out []DanglingKind
	for _, kind := range danglingKindOrder {
		if CleanableDanglingKind(kind) {
			out = append(out, kind)
		}
	}
	return out
}

// ScanDangling inspects cloma's state directories for leftovers that belong to
// sandboxes the sandbox CLI no longer knows about. It requires a working
// sandbox CLI: without a trustworthy list of live sandboxes it is not safe to
// classify anything as dangling.
func ScanDangling(ctx context.Context) (*DanglingReport, error) {
	return ScanDanglingWithOptions(ctx, DanglingOptions{})
}

// ScanDanglingWithOptions is ScanDangling with a retention filter. Scanning is
// always a dry run; nothing is deleted.
func ScanDanglingWithOptions(ctx context.Context, opts DanglingOptions) (*DanglingReport, error) {
	live, err := liveSandboxNames(ctx)
	if err != nil {
		return nil, err
	}
	report := scanDangling(ctx, live)
	applyDanglingOptions(report, opts)
	return report, nil
}

// CleanDangling removes leftover items in the selected categories. It rescans
// first so a sandbox created or removed after the UI's scan is never treated as
// stale. The report returned is the scan the cleanup was based on.
func CleanDangling(ctx context.Context, kinds []DanglingKind) (*DanglingReport, *CleanResult, error) {
	return CleanDanglingWithOptions(ctx, kinds, DanglingOptions{})
}

// CleanDanglingWithOptions is CleanDangling with a retention filter applied to
// the rescanned report, so the cleanup never removes an item that became
// active after the original scan.
func CleanDanglingWithOptions(ctx context.Context, kinds []DanglingKind, opts DanglingOptions) (*DanglingReport, *CleanResult, error) {
	selected, err := normalizeKinds(kinds)
	if err != nil {
		return nil, nil, err
	}
	live, err := liveSandboxNames(ctx)
	if err != nil {
		return nil, nil, err
	}
	report := scanDangling(ctx, live)
	applyDanglingOptions(report, opts)
	result := cleanDanglingReport(report, selected)
	return report, result, nil
}

// applyDanglingOptions filters a report by age and recomputes category totals.
func applyDanglingOptions(report *DanglingReport, opts DanglingOptions) {
	report.OlderThanSeconds = int64(opts.OlderThan / time.Second)
	if opts.OlderThan <= 0 {
		return
	}
	cutoff := time.Now().Add(-opts.OlderThan)
	kept := report.Items[:0]
	for _, item := range report.Items {
		// An item with no usable timestamp is excluded from a retention-filtered
		// scan: without knowing its age, deleting it would not honor the policy.
		if item.Modified.IsZero() || !item.Modified.Before(cutoff) {
			continue
		}
		kept = append(kept, item)
	}
	report.Items = append([]DanglingItem(nil), kept...)
	if report.Items == nil {
		report.Items = []DanglingItem{}
	}
	buildDanglingCategories(report)
}

// buildDanglingCategories recomputes category counts, sizes, and the
// reclaimable/unverified split from Items.
func buildDanglingCategories(report *DanglingReport) {
	report.Categories = report.Categories[:0]
	report.TotalSizeBytes = 0
	report.ReclaimableBytes = 0
	report.UnverifiedBytes = 0
	for _, item := range report.Items {
		report.TotalSizeBytes += item.SizeBytes
		if item.Verified {
			report.ReclaimableBytes += item.SizeBytes
		} else {
			report.UnverifiedBytes += item.SizeBytes
		}
	}
	for _, kind := range danglingKindOrder {
		info := danglingKindInfoByKind[kind]
		cat := DanglingCategory{
			Kind:        kind,
			Label:       info.Label,
			Description: info.Description,
			Cleanable:   CleanableDanglingKind(kind),
		}
		for _, item := range report.Items {
			if item.Kind == kind {
				cat.Count++
				cat.SizeBytes += item.SizeBytes
			}
		}
		report.Categories = append(report.Categories, cat)
	}
}

func normalizeKinds(kinds []DanglingKind) ([]DanglingKind, error) {
	if len(kinds) == 0 {
		return nil, fmt.Errorf("no leftover categories selected")
	}
	wanted := make(map[DanglingKind]bool, len(kinds))
	for _, kind := range kinds {
		if !ValidDanglingKind(kind) {
			return nil, fmt.Errorf("unknown leftover category %q", kind)
		}
		if !CleanableDanglingKind(kind) {
			return nil, fmt.Errorf("category %q is informational and cannot be cleaned", kind)
		}
		wanted[kind] = true
	}
	var out []DanglingKind
	for _, kind := range danglingKindOrder {
		if wanted[kind] {
			out = append(out, kind)
		}
	}
	return out, nil
}

func liveSandboxNames(ctx context.Context) ([]string, error) {
	sandboxes, err := ListContext(ctx)
	if err != nil {
		return nil, fmt.Errorf("failed to list live sandboxes (refusing to guess what is leftover): %w", err)
	}
	names := make([]string, 0, len(sandboxes))
	for _, sb := range sandboxes {
		names = append(names, sb.Name)
	}
	return names, nil
}

// scanDangling is the live-list-injected implementation used by tests.
func scanDangling(ctx context.Context, live []string) *DanglingReport {
	report := &DanglingReport{
		Items:         []DanglingItem{},
		Categories:    []DanglingCategory{},
		LiveSandboxes: append([]string(nil), live...),
		ScannedAt:     time.Now(),
	}

	liveSet := make(map[string]bool, len(live))
	for _, name := range live {
		liveSet[name] = true
	}
	sort.Strings(report.LiveSandboxes)

	stateDir := StateDir()
	regDir := filepath.Join(stateDir, sandboxRegistryDir)
	wsDir := filepath.Join(stateDir, "workspaces")
	tmpfsDir := workspace.TmpfsBaseDir()
	vmDir := dockerVMDir()

	// Workspaces referenced by live sandboxes are never considered leftover.
	referenced := make(map[string]string)
	// tmpfs candidates recorded in any registry entry. A stale entry is how a
	// /tmp fallback workspace is identified safely (so unrelated cloma-*
	// directories under /tmp are not mistaken for workspaces).
	tmpfsByRegistry := make(map[string]string)

	regEntries, err := os.ReadDir(regDir)
	if err != nil && !os.IsNotExist(err) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("cannot read registry %s: %v", regDir, err))
	}
	for _, entry := range regEntries {
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		// Only cloma-created names. Leave anything else in the directory alone.
		if !strings.HasPrefix(name, "cloma-") {
			continue
		}
		path := filepath.Join(regDir, name)
		if meta, err := readMeta(name); err == nil && meta.Workspace != "" {
			ws := filepath.Clean(meta.Workspace)
			if liveSet[name] {
				referenced[ws] = name
			}
			if workspace.IsTmpfsWorkspace(ws) {
				tmpfsByRegistry[ws] = name
			}
		}
		if !liveSet[name] {
			size, files, modified := pathSize(ctx, path)
			report.Items = append(report.Items, DanglingItem{
				Kind:      DanglingRegistry,
				Name:      name,
				Path:      path,
				SizeBytes: size,
				Files:     files,
				Modified:  modified,
				Verified:  true,
				Evidence:  "cloma registry entry",
				Reason:    "sandbox no longer exists",
			})
		}
	}

	// Scratch workspaces created by cloma under ~/.cloma/workspaces.
	wsEntries, err := os.ReadDir(wsDir)
	if err != nil && !os.IsNotExist(err) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("cannot read workspaces %s: %v", wsDir, err))
	}
	for _, entry := range wsEntries {
		if entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "cloma-") {
			continue
		}
		path := filepath.Join(wsDir, name)
		if _, ok := referenced[filepath.Clean(path)]; ok {
			continue
		}
		// A workspace named exactly like a live sandbox is protected even when
		// its registry entry is missing.
		if liveSet[name] {
			continue
		}
		size, files, modified := pathSize(ctx, path)
		report.Items = append(report.Items, DanglingItem{
			Kind:      DanglingWorkspace,
			Name:      name,
			Path:      path,
			SizeBytes: size,
			Files:     files,
			Modified:  modified,
			Verified:  true,
			Evidence:  "cloma workspace directory",
			Reason:    "not referenced by any sandbox",
		})
	}

	// tmpfs mount points created by cloma under ~/.cloma/tmpfs.
	seenTmpfs := make(map[string]bool)
	tmpfsEntries, err := os.ReadDir(tmpfsDir)
	if err != nil && !os.IsNotExist(err) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("cannot read tmpfs dir %s: %v", tmpfsDir, err))
	}
	for _, entry := range tmpfsEntries {
		if entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "cloma-") {
			continue
		}
		path := filepath.Join(tmpfsDir, name)
		if _, ok := referenced[filepath.Clean(path)]; ok {
			continue
		}
		if liveSet[name] {
			continue
		}
		seenTmpfs[filepath.Clean(path)] = true
		report.Items = append(report.Items, danglingTmpfsItem(ctx, name, path))
	}
	// tmpfs workspaces recorded in the registry but stored elsewhere (the
	// /tmp/cloma-<sandbox> fallback). Only entries that are known cloma
	// workspaces are considered.
	for path, name := range tmpfsByRegistry {
		if liveSet[name] {
			continue
		}
		if seenTmpfs[path] {
			continue
		}
		if _, err := os.Lstat(path); err != nil {
			continue
		}
		seenTmpfs[path] = true
		report.Items = append(report.Items, danglingTmpfsItem(ctx, name, path))
	}

	// Docker sandbox VM state for sandboxes that no longer exist.
	vmEntries, err := os.ReadDir(vmDir)
	if err != nil && !os.IsNotExist(err) {
		report.Warnings = append(report.Warnings, fmt.Sprintf("cannot read VM state %s: %v", vmDir, err))
	}
	for _, entry := range vmEntries {
		if entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		name := entry.Name()
		if !strings.HasPrefix(name, "cloma-") || liveSet[name] {
			continue
		}
		path := filepath.Join(vmDir, name)
		size, files, modified := pathSize(ctx, path)
		verified, evidence := clomaOwnershipEvidence(name)
		kind := DanglingVM
		reason := "sandbox VM state has no live sandbox"
		if !verified {
			kind = DanglingVMUnverified
			reason = "no cloma registry entry or tombstone proves ownership; kept untouched"
		}
		report.Items = append(report.Items, DanglingItem{
			Kind:      kind,
			Name:      name,
			Path:      path,
			SizeBytes: size,
			Files:     files,
			Modified:  modified,
			Verified:  verified,
			Evidence:  evidence,
			Reason:    reason,
		})
	}

	// Completed network captures and their metadata.
	scanNetworkCaptures(ctx, report)

	sortDanglingItems(report.Items)
	buildDanglingCategories(report)
	return report
}

func danglingTmpfsItem(ctx context.Context, name, path string) DanglingItem {
	size, files, modified := pathSize(ctx, path)
	return DanglingItem{
		Kind:      DanglingTmpfs,
		Name:      name,
		Path:      path,
		SizeBytes: size,
		Files:     files,
		Modified:  modified,
		Mounted:   workspace.IsMounted(path),
		Verified:  true,
		Evidence:  "cloma ephemeral workspace",
		Reason:    "ephemeral workspace left behind",
	}
}

// networkCaptureDir returns the host directory used by `cloma net capture`
// and the network monitor, honoring the same overrides as internal/netmon.
func networkCaptureDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLOMA_NET_CAPTURE_DIR")); dir != "" {
		return dir
	}
	if state := strings.TrimSpace(os.Getenv("CLOMA_STATE_DIR")); state != "" {
		return filepath.Join(state, "net", "captures")
	}
	return filepath.Join(StateDir(), "net", "captures")
}

// captureFilePattern matches the files cloma writes for one capture:
// <id>.json (metadata), <id>.pcap (downloaded capture), <id>.pcap.tmp
// (download in progress) and <id>.<nanos>.tmp (metadata write in progress).
var captureFilePattern = regexp.MustCompile(
	`^(cap-[0-9]+-[0-9a-f]{8})(\.json|\.pcap|\.pcap\.tmp|\.[0-9]+\.tmp)$`)

type networkCaptureMeta struct {
	ID        string     `json:"id"`
	Sandbox   string     `json:"sandbox"`
	Status    string     `json:"status"`
	StartedAt time.Time  `json:"started_at"`
	StoppedAt *time.Time `json:"stopped_at"`
	Packets   int64      `json:"packets"`
	Error     string     `json:"error"`
}

func captureFileName(name string) (id, kind string, ok bool) {
	m := captureFilePattern.FindStringSubmatch(name)
	if m == nil {
		return "", "", false
	}
	id = m[1]
	switch m[2] {
	case ".json":
		return id, "json", true
	case ".pcap":
		return id, "pcap", true
	case ".pcap.tmp":
		return id, "pcap-tmp", true
	default:
		return id, "meta-tmp", true
	}
}

func isCaptureFilePath(path string) bool {
	return captureFilePattern.MatchString(filepath.Base(path))
}

func captureStatusActive(status string) bool {
	switch strings.ToLower(strings.TrimSpace(status)) {
	case "starting", "running", "stopping":
		return true
	}
	return false
}

func allCaptureTempFiles(files []string) bool {
	if len(files) == 0 {
		return false
	}
	for _, path := range files {
		if !strings.HasSuffix(path, ".tmp") {
			return false
		}
	}
	return true
}

// scanNetworkCaptures adds completed/failed captures and stale capture temp
// files. Active captures are skipped: their metadata is needed to stop them,
// and their pcap is still in the sandbox.
func scanNetworkCaptures(ctx context.Context, report *DanglingReport) {
	dir := networkCaptureDir()
	entries, err := os.ReadDir(dir)
	if err != nil {
		if !os.IsNotExist(err) {
			report.Warnings = append(report.Warnings,
				fmt.Sprintf("cannot read network captures %s: %v", dir, err))
		}
		return
	}

	type captureGroup struct {
		id       string
		files    []string
		jsonPath string
		pcapPath string
		hasJSON  bool
		meta     networkCaptureMeta
		metaOK   bool
	}
	groups := make(map[string]*captureGroup)
	for _, entry := range entries {
		if entry.IsDir() || entry.Type()&fs.ModeSymlink != 0 {
			continue
		}
		id, kind, ok := captureFileName(entry.Name())
		if !ok {
			continue
		}
		group := groups[id]
		if group == nil {
			group = &captureGroup{id: id}
			groups[id] = group
		}
		path := filepath.Join(dir, entry.Name())
		group.files = append(group.files, path)
		switch kind {
		case "json":
			group.jsonPath = path
			group.hasJSON = true
		case "pcap":
			group.pcapPath = path
		}
	}

	for _, group := range groups {
		if group.hasJSON {
			if data, readErr := os.ReadFile(group.jsonPath); readErr == nil {
				var meta networkCaptureMeta
				if jsonUnmarshal(data, &meta) == nil {
					group.meta = meta
					group.metaOK = true
				}
			}
		}
		if group.metaOK && captureStatusActive(group.meta.Status) {
			continue
		}

		var size, files int64
		var newest time.Time
		for _, path := range group.files {
			fileSize, fileCount, modified := pathSize(ctx, path)
			size += fileSize
			files += fileCount
			if modified.After(newest) {
				newest = modified
			}
		}
		// A group with only temp files and no metadata may be a write or
		// download in progress. Leave recent ones alone.
		if !group.hasJSON && allCaptureTempFiles(group.files) &&
			!newest.IsZero() && time.Since(newest) < time.Hour {
			continue
		}
		if newest.IsZero() && group.metaOK {
			if group.meta.StoppedAt != nil {
				newest = *group.meta.StoppedAt
			}
			if newest.IsZero() {
				newest = group.meta.StartedAt
			}
		}

		primary := group.pcapPath
		if primary == "" {
			primary = group.jsonPath
		}
		if primary == "" && len(group.files) > 0 {
			primary = group.files[0]
		}

		reason := "network capture"
		switch {
		case !group.hasJSON:
			reason = "capture file without metadata"
		case !group.metaOK:
			reason = "unreadable capture metadata"
		default:
			if group.meta.Sandbox != "" {
				reason += " for " + group.meta.Sandbox
			}
			if group.meta.Status != "" {
				reason += " (" + group.meta.Status + ")"
			}
			if group.meta.Packets > 0 {
				reason += fmt.Sprintf(", %d packets", group.meta.Packets)
			}
			if group.meta.Error != "" {
				reason += ": " + group.meta.Error
			}
		}
		if !group.hasJSON && allCaptureTempFiles(group.files) {
			reason = "orphaned capture temp file"
		}

		report.Items = append(report.Items, DanglingItem{
			Kind:      DanglingCapture,
			Name:      group.id,
			Path:      primary,
			Paths:     append([]string(nil), group.files...),
			SizeBytes: size,
			Files:     files,
			Modified:  newest,
			Verified:  true,
			Evidence:  "cloma network capture",
			Reason:    reason,
		})
	}
}

func sortDanglingItems(items []DanglingItem) {
	rank := make(map[DanglingKind]int, len(danglingKindOrder))
	for i, kind := range danglingKindOrder {
		rank[kind] = i
	}
	sort.SliceStable(items, func(i, j int) bool {
		if rank[items[i].Kind] != rank[items[j].Kind] {
			return rank[items[i].Kind] < rank[items[j].Kind]
		}
		if items[i].SizeBytes != items[j].SizeBytes {
			return items[i].SizeBytes > items[j].SizeBytes
		}
		return items[i].Path < items[j].Path
	})
}

// cleanDanglingReport deletes the selected items from an already-computed
// report, applying a path guard for every category.
func cleanDanglingReport(report *DanglingReport, kinds []DanglingKind) *CleanResult {
	selected := make(map[DanglingKind]bool, len(kinds))
	for _, kind := range kinds {
		selected[kind] = true
	}
	result := &CleanResult{Removed: []DanglingItem{}}
	stateDir := StateDir()
	regDir := filepath.Join(stateDir, sandboxRegistryDir)
	wsDir := filepath.Join(stateDir, "workspaces")
	vmDir := dockerVMDir()

	for _, item := range report.Items {
		if !selected[item.Kind] {
			continue
		}
		// Ownership proof is mandatory, and unverified VM state is never
		// cleanable. Both checks are defense in depth for the destructive path.
		if !item.Verified || !CleanableDanglingKind(item.Kind) {
			continue
		}
		if err := removeDanglingItem(item, regDir, wsDir, vmDir); err != nil {
			result.Errors = append(result.Errors, DanglingError{
				Kind:  item.Kind,
				Path:  item.Path,
				Error: err.Error(),
			})
			continue
		}
		result.Removed = append(result.Removed, item)
		result.RemovedCount++
		result.FreedBytes += item.SizeBytes
	}
	return result
}

func removeDanglingItem(item DanglingItem, regDir, wsDir, vmDir string) error {
	name := filepath.Base(item.Path)
	// Capture files use cap-* names and have their own, stricter guard below.
	if item.Kind != DanglingCapture && !strings.HasPrefix(name, "cloma-") {
		return fmt.Errorf("refusing to remove %s: not a cloma-managed name", item.Path)
	}

	switch item.Kind {
	case DanglingRegistry:
		if !isDirectChild(regDir, item.Path) {
			return fmt.Errorf("refusing to remove %s: outside %s", item.Path, regDir)
		}
		if err := os.Remove(item.Path); err != nil && !os.IsNotExist(err) {
			return err
		}
		return nil

	case DanglingWorkspace:
		if !isDirectChild(wsDir, item.Path) {
			return fmt.Errorf("refusing to remove %s: outside %s", item.Path, wsDir)
		}
		return os.RemoveAll(item.Path)

	case DanglingTmpfs:
		if !workspace.IsTmpfsWorkspace(item.Path) {
			return fmt.Errorf("refusing to remove %s: not a cloma ephemeral workspace", item.Path)
		}
		return workspace.UnmountTmpfs(item.Path)

	case DanglingCapture:
		dir := networkCaptureDir()
		paths := item.Paths
		if len(paths) == 0 {
			paths = []string{item.Path}
		}
		for _, path := range paths {
			if !isDirectChild(dir, path) {
				return fmt.Errorf("refusing to remove %s: outside %s", path, dir)
			}
			if !isCaptureFilePath(path) {
				return fmt.Errorf("refusing to remove %s: not a cloma capture file", path)
			}
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
		return nil

	case DanglingVM:
		if !isDirectChild(vmDir, item.Path) {
			return fmt.Errorf("refusing to remove %s: outside %s", item.Path, vmDir)
		}
		return os.RemoveAll(item.Path)

	case DanglingVMUnverified:
		return fmt.Errorf("refusing to remove %s: no cloma ownership record", item.Path)

	default:
		return fmt.Errorf("unknown leftover category %q", item.Kind)
	}
}

// clomaOwnershipEvidence reports whether cloma can prove it owns a sandbox
// name. A live/stale registry entry, or a tombstone written when cloma removed
// the sandbox, is proof. A Docker VM directory that merely matches the cloma-
// prefix is not.
func clomaOwnershipEvidence(sandboxName string) (bool, string) {
	if _, err := os.Stat(registryPath(sandboxName)); err == nil {
		return true, "cloma registry entry"
	}
	if record, err := HasTombstone(sandboxName); err == nil && record != nil {
		if record.RemovedAt.IsZero() {
			return true, "cloma ownership tombstone"
		}
		return true, "cloma tombstone (removed " + record.RemovedAt.Format("2006-01-02") + ")"
	}
	return false, ""
}

func dockerVMDir() string {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	return filepath.Join(home, ".docker", "sandboxes", "vm")
}

// isDirectChild reports whether path is exactly one path segment below base.
func isDirectChild(base, path string) bool {
	base = filepath.Clean(base)
	path = filepath.Clean(path)
	rel, err := filepath.Rel(base, path)
	if err != nil {
		return false
	}
	if rel == "." || rel == ".." || strings.HasPrefix(rel, ".."+string(filepath.Separator)) {
		return false
	}
	return !strings.ContainsRune(rel, filepath.Separator)
}

// pathSize returns the allocated disk bytes of regular files below path, how
// many files were counted, and the newest modification time seen (including
// the path itself). Allocated blocks are used instead of logical file length:
// Docker VM images such as Docker.raw are sparse, so their apparent size can
// be far larger than the space reclaiming them would actually return. Symlinks
// are not followed, so this cannot escape the directory being inspected.
// Cancellation stops the walk early and returns the partial result.
func pathSize(ctx context.Context, path string) (int64, int64, time.Time) {
	info, err := os.Lstat(path)
	if err != nil {
		return 0, 0, time.Time{}
	}
	newest := info.ModTime()
	if !info.IsDir() {
		if info.Mode().IsRegular() {
			return allocatedBytes(info), 1, newest
		}
		return 0, 0, newest
	}

	var total, files int64
	_ = filepath.WalkDir(path, func(_ string, d fs.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		info, statErr := d.Info()
		if statErr == nil && info.ModTime().After(newest) {
			newest = info.ModTime()
		}
		if d.IsDir() {
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			return nil
		}
		if statErr != nil || !info.Mode().IsRegular() {
			return nil
		}
		total += allocatedBytes(info)
		files++
		return nil
	})
	return total, files, newest
}

// allocatedBytes returns the disk space a file actually occupies. On Unix the
// stat blocks count is in 512-byte units. Filesystems that do not expose it
// fall back to the logical size.
func allocatedBytes(info os.FileInfo) int64 {
	if st, ok := info.Sys().(*syscall.Stat_t); ok {
		return int64(st.Blocks) * 512
	}
	return info.Size()
}
