package netmon

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/fsan/cloma/internal/sandbox"
)

// CaptureStatus is the lifecycle state of one packet capture.
type CaptureStatus string

const (
	CaptureStarting  CaptureStatus = "starting"
	CaptureRunning   CaptureStatus = "running"
	CaptureStopping  CaptureStatus = "stopping"
	CaptureCompleted CaptureStatus = "completed"
	CaptureError     CaptureStatus = "error"
)

// Capture describes one tcpdump session and its downloaded pcap file.
type Capture struct {
	ID        string        `json:"id"`
	Sandbox   string        `json:"sandbox"`
	Status    CaptureStatus `json:"status"`
	Filter    string        `json:"filter,omitempty"`
	Interface string        `json:"interface"`
	Snaplen   int           `json:"snaplen"`
	StartedAt time.Time     `json:"started_at"`
	StoppedAt *time.Time    `json:"stopped_at,omitempty"`
	File      string        `json:"file,omitempty"`
	Size      int64         `json:"size"`
	Packets   int64         `json:"packets"`
	Error     string        `json:"error,omitempty"`
}

// Running reports whether tcpdump is still writing this capture.
func (c Capture) Running() bool {
	return c.Status == CaptureStarting || c.Status == CaptureRunning || c.Status == CaptureStopping
}

// CaptureOptions configures one capture.
type CaptureOptions struct {
	// Filter is an optional BPF expression (for example "tcp port 443").
	Filter string
	// Interface defaults to "any", which captures all interfaces in the VM
	// (Linux cooked capture) including loopback.
	Interface string
	// Snaplen is the per-packet capture length; 0 uses the full-packet default.
	Snaplen int
}

// CapturePackets is the packet list for one capture.
type CapturePackets struct {
	Capture Capture  `json:"capture"`
	Packets []Packet `json:"packets"`
	Total   int64    `json:"total"`
	Matched int64    `json:"matched"`
	Filter  string   `json:"filter,omitempty"`
}

// Errors returned by the capture manager.
var (
	ErrCaptureNotFound = errors.New("capture not found")
	ErrCaptureRunning  = errors.New("capture is still running; stop it before reading packets")
	ErrCaptureNoPcap   = errors.New("capture has no pcap file")
)

const (
	captureSandboxDir      = "/tmp/cloma-captures"
	captureIDPrefix        = "cap-"
	defaultSnaplen         = 262144
	captureStartTimeout    = 180 * time.Second
	captureStopTimeout     = 45 * time.Second
	captureDownloadTimeout = 120 * time.Second
)

// captureStartScript installs tcpdump on demand (new sandboxes get it during
// provisioning), starts it detached, and verifies it survived startup.
//
// Arguments: $1 id, $2 BPF filter, $3 interface, $4 snaplen.
const captureStartScript = `set -e
umask 077
id="$1"
filter="$2"
iface="$3"
snaplen="$4"
dir=/tmp/cloma-captures
mkdir -p "$dir"
chmod 700 "$dir" 2>/dev/null || true

if ! command -v tcpdump >/dev/null 2>&1; then
    if command -v apt-get >/dev/null 2>&1; then
        apt-get update >/dev/null
        DEBIAN_FRONTEND=noninteractive apt-get install -y --no-install-recommends tcpdump >/dev/null
    fi
fi
if ! command -v tcpdump >/dev/null 2>&1; then
    echo "tcpdump is not installed in the sandbox" >&2
    exit 127
fi

pcap="$dir/$id.pcap"
log="$dir/$id.log"
pidfile="$dir/$id.pid"
rm -f "$pcap" "$log" "$pidfile"

launch() {
    if command -v setsid >/dev/null 2>&1; then
        setsid tcpdump -i "$iface" -n -U -s "$snaplen" -w "$pcap" "$@" >"$log" 2>&1 &
    else
        nohup tcpdump -i "$iface" -n -U -s "$snaplen" -w "$pcap" "$@" >"$log" 2>&1 &
    fi
    pid=$!
}

if [ -n "$filter" ]; then
    launch "$filter"
else
    launch
fi

n=0
while [ "$n" -lt 10 ]; do
    if ! kill -0 "$pid" 2>/dev/null; then
        echo "tcpdump failed to start:" >&2
        cat "$log" >&2 2>/dev/null || true
        exit 1
    fi
    sleep 0.2
    n=$((n+1))
done
printf '%s\n' "$pid" > "$pidfile"
`

// captureStopScript stops tcpdump, waits briefly for it to flush, and verifies
// that a non-empty pcap exists.
//
// SIGTERM is sent first because asynchronous shell children commonly ignore
// SIGINT; tcpdump is SIGKILLed only as a last resort. Classic pcap has no
// trailer, so even a hard kill leaves every fully written record readable.
//
// Arguments: $1 id.
const captureStopScript = `set -e
id="$1"
dir=/tmp/cloma-captures
pidfile="$dir/$id.pid"
pcap="$dir/$id.pcap"
if [ -f "$pidfile" ]; then
    pid=$(cat "$pidfile")
    if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "$pid" 2>/dev/null || true
        sleep 0.2
        if kill -0 "$pid" 2>/dev/null; then
            kill -INT "$pid" 2>/dev/null || true
        fi
        n=0
        while kill -0 "$pid" 2>/dev/null && [ "$n" -lt 30 ]; do
            # A dead-but-unreaped process is done capturing; stop waiting.
            if [ -r "/proc/$pid/stat" ]; then
                state=$(awk '{print $3}' "/proc/$pid/stat" 2>/dev/null || true)
                if [ "$state" = "Z" ]; then
                    break
                fi
            fi
            sleep 0.1
            n=$((n+1))
        done
        kill -KILL "$pid" 2>/dev/null || true
    fi
fi
rm -f "$pidfile"
[ -s "$pcap" ] || { echo "capture produced no data" >&2; exit 1; }
`

// captureCleanupScript stops any stray tcpdump and removes sandbox-side files.
// It is best-effort and is also used after a successful download.
const captureCleanupScript = `id="$1"
dir=/tmp/cloma-captures
pidfile="$dir/$id.pid"
if [ -f "$pidfile" ]; then
    pid=$(cat "$pidfile")
    if kill -0 "$pid" 2>/dev/null; then
        kill -TERM "$pid" 2>/dev/null || true
        kill -INT "$pid" 2>/dev/null || true
    fi
fi
rm -f "$dir/$id.pcap" "$dir/$id.pid" "$dir/$id.log"
`

// CaptureManager records tcpdump sessions across one or more sandboxes.
//
// tcpdump runs detached inside the sandbox, so a capture survives the CLI or
// API server that started it. Session metadata and downloaded pcap files live
// on the host (by default ~/.cloma/net/captures), which lets `cloma net
// capture` and `cloma net serve` share the same captures.
type CaptureManager struct {
	// Dir is the host directory for metadata and pcap files. Empty uses
	// CLOMA_NET_CAPTURE_DIR, CLOMA_STATE_DIR/net/captures, or
	// ~/.cloma/net/captures.
	Dir string
	// Exec runs a command as root inside a sandbox. Empty uses execInSandbox.
	Exec ExecFunc
	// Download streams a sandbox pcap into dest. Empty uses `sbx exec ... cat`.
	Download func(ctx context.Context, sandboxName, id, dest string) error
	// ListSandboxes discovers sandboxes. Empty uses sandbox.ListContext.
	ListSandboxes func(ctx context.Context) ([]SandboxStatus, error)

	// stopMu serializes stop/download/cleanup so concurrent stop requests for
	// the same capture cannot race on the pcap or pid files.
	stopMu sync.Mutex
}

// NewCaptureManager returns a manager with production defaults.
func NewCaptureManager() *CaptureManager { return &CaptureManager{} }

func defaultCaptureDir() string {
	if dir := strings.TrimSpace(os.Getenv("CLOMA_NET_CAPTURE_DIR")); dir != "" {
		return dir
	}
	if state := strings.TrimSpace(os.Getenv("CLOMA_STATE_DIR")); state != "" {
		return filepath.Join(state, "net", "captures")
	}
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		home = "."
	}
	return filepath.Join(home, ".cloma", "net", "captures")
}

func (m *CaptureManager) captureDir() (string, error) {
	dir := m.Dir
	if dir == "" {
		dir = defaultCaptureDir()
	}
	if err := os.MkdirAll(dir, 0700); err != nil {
		return "", fmt.Errorf("failed to create capture directory %s: %w", dir, err)
	}
	// Keep pcap and metadata private even when the directory already existed.
	_ = os.Chmod(dir, 0700)
	return dir, nil
}

func (m *CaptureManager) exec(ctx context.Context, sandboxName string, args ...string) (string, error) {
	if m.Exec != nil {
		return m.Exec(ctx, sandboxName, args...)
	}
	return execInSandbox(ctx, sandboxName, args...)
}

func (m *CaptureManager) download(ctx context.Context, sandboxName, id, dest string) error {
	if m.Download != nil {
		return m.Download(ctx, sandboxName, id, dest)
	}
	return downloadCaptureFile(ctx, sandboxName, id, dest)
}

func (m *CaptureManager) listSandboxes(ctx context.Context) ([]SandboxStatus, error) {
	if m.ListSandboxes != nil {
		return m.ListSandboxes(ctx)
	}
	return (&SandboxSource{}).Sandboxes(ctx)
}

var captureIDPattern = regexp.MustCompile(`^cap-[0-9]+-[0-9a-f]{8}$`)

func validateCaptureID(id string) error {
	if !captureIDPattern.MatchString(id) {
		return fmt.Errorf("invalid capture id %q", id)
	}
	return nil
}

func newCaptureID() (string, error) {
	var raw [4]byte
	if _, err := rand.Read(raw[:]); err != nil {
		return "", fmt.Errorf("failed to generate capture id: %w", err)
	}
	return fmt.Sprintf("%s%d-%s", captureIDPrefix, time.Now().Unix(), hex.EncodeToString(raw[:])), nil
}

func validateCaptureFilter(filter string) error {
	if len(filter) > 512 {
		return fmt.Errorf("capture filter is too long (max 512 bytes)")
	}
	for _, r := range filter {
		if r < 0x20 || r == 0x7f {
			return fmt.Errorf("capture filter contains control characters")
		}
	}
	return nil
}

func validateCaptureInterface(name string) error {
	if name == "" {
		return fmt.Errorf("capture interface is required")
	}
	if len(name) > 32 {
		return fmt.Errorf("capture interface is too long")
	}
	for _, r := range name {
		ok := r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
			r == '.' || r == '_' || r == '-' || r == ':' || r == '@'
		if !ok {
			return fmt.Errorf("invalid character %q in capture interface", r)
		}
	}
	return nil
}

// Start launches a detached tcpdump capture in one sandbox.
func (m *CaptureManager) Start(ctx context.Context, sandboxName string, opts CaptureOptions) (*Capture, error) {
	sandboxName = strings.TrimSpace(sandboxName)
	if sandboxName == "" {
		return nil, fmt.Errorf("sandbox name is required")
	}
	filter := strings.TrimSpace(opts.Filter)
	if err := validateCaptureFilter(filter); err != nil {
		return nil, err
	}
	iface := strings.TrimSpace(opts.Interface)
	if iface == "" {
		iface = "any"
	}
	if err := validateCaptureInterface(iface); err != nil {
		return nil, err
	}
	snaplen := opts.Snaplen
	if snaplen <= 0 {
		snaplen = defaultSnaplen
	}
	if snaplen > 262144 {
		return nil, fmt.Errorf("capture snaplen %d is too large (max 262144)", snaplen)
	}

	listCtx, cancelList := context.WithTimeout(ctx, discoveryTimeout)
	statuses, err := m.listSandboxes(listCtx)
	cancelList()
	if err != nil {
		return nil, fmt.Errorf("failed to list sandboxes: %w", err)
	}
	var status *SandboxStatus
	for i := range statuses {
		if statuses[i].Name == sandboxName {
			status = &statuses[i]
			break
		}
	}
	if status == nil {
		return nil, fmt.Errorf("sandbox %q not found", sandboxName)
	}
	if !IsRunning(status.Status) {
		return nil, fmt.Errorf("sandbox %s is %s; start it before capturing", sandboxName, status.Status)
	}

	id, err := newCaptureID()
	if err != nil {
		return nil, err
	}
	capture := &Capture{
		ID:        id,
		Sandbox:   sandboxName,
		Status:    CaptureStarting,
		Filter:    filter,
		Interface: iface,
		Snaplen:   snaplen,
		StartedAt: time.Now(),
	}
	if err := m.writeCapture(capture); err != nil {
		return nil, err
	}

	startCtx, cancel := context.WithTimeout(ctx, captureStartTimeout)
	defer cancel()
	if _, err := m.exec(startCtx, sandboxName, "sh", "-c", captureStartScript,
		"sh", id, filter, iface, strconv.Itoa(snaplen)); err != nil {
		capture.Status = CaptureError
		capture.Error = err.Error()
		_ = m.writeCapture(capture)
		return capture, err
	}

	capture.Status = CaptureRunning
	capture.StartedAt = time.Now()
	if err := m.writeCapture(capture); err != nil {
		return capture, err
	}
	return capture, nil
}

// Stop ends a capture, downloads the pcap to the host, and decodes its header
// to count packets. Stopping an already completed capture is a no-op.
func (m *CaptureManager) Stop(ctx context.Context, id string) (*Capture, error) {
	m.stopMu.Lock()
	defer m.stopMu.Unlock()

	capture, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if capture.Status == CaptureCompleted {
		return capture, nil
	}

	capture.Status = CaptureStopping
	_ = m.writeCapture(capture)

	stopCtx, cancel := context.WithTimeout(ctx, captureStopTimeout)
	_, stopErr := m.exec(stopCtx, capture.Sandbox, "sh", "-c", captureStopScript, "sh", id)
	cancel()

	dir, err := m.captureDir()
	if err != nil {
		return nil, err
	}
	dest := filepath.Join(dir, id+".pcap")
	tmp := dest + ".tmp"
	_ = os.Remove(tmp)

	downloadCtx, cancel := context.WithTimeout(ctx, captureDownloadTimeout)
	downloadErr := m.download(downloadCtx, capture.Sandbox, id, tmp)
	cancel()
	if downloadErr != nil {
		capture.Status = CaptureError
		if stopErr != nil {
			capture.Error = stopErr.Error() + "; " + downloadErr.Error()
		} else {
			capture.Error = downloadErr.Error()
		}
		_ = m.writeCapture(capture)
		return capture, downloadErr
	}
	if err := os.Rename(tmp, dest); err != nil {
		_ = os.Remove(tmp)
		capture.Status = CaptureError
		capture.Error = fmt.Sprintf("failed to store capture file: %v", err)
		_ = m.writeCapture(capture)
		return capture, err
	}

	if stat, err := os.Stat(dest); err == nil {
		capture.Size = stat.Size()
	}
	packetCount, countErr := CountPcap(dest)
	capture.Packets = packetCount
	capture.File = dest
	now := time.Now()
	capture.StoppedAt = &now
	capture.Status = CaptureCompleted
	switch {
	case countErr != nil:
		capture.Error = "pcap decode: " + countErr.Error()
	case stopErr != nil:
		capture.Error = "stop: " + stopErr.Error()
	}
	_ = m.writeCapture(capture)

	// The sandbox copy is no longer needed once downloaded.
	cleanupCtx, cancelCleanup := context.WithTimeout(context.Background(), 15*time.Second)
	_, _ = m.exec(cleanupCtx, capture.Sandbox, "sh", "-c", captureCleanupScript, "sh", id)
	cancelCleanup()

	return capture, nil
}

// Get returns one capture's metadata.
func (m *CaptureManager) Get(id string) (*Capture, error) {
	if err := validateCaptureID(id); err != nil {
		return nil, err
	}
	dir, err := m.captureDir()
	if err != nil {
		return nil, err
	}
	data, err := os.ReadFile(filepath.Join(dir, id+".json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil, ErrCaptureNotFound
	}
	if err != nil {
		return nil, err
	}
	var capture Capture
	if err := json.Unmarshal(data, &capture); err != nil {
		return nil, fmt.Errorf("failed to read capture %s: %w", id, err)
	}
	return &capture, nil
}

// List returns all captures, newest first.
func (m *CaptureManager) List() ([]Capture, error) {
	dir, err := m.captureDir()
	if err != nil {
		return nil, err
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		return nil, err
	}
	captures := make([]Capture, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if entry.IsDir() || !strings.HasSuffix(name, ".json") {
			continue
		}
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		var capture Capture
		if err := json.Unmarshal(data, &capture); err != nil {
			continue
		}
		captures = append(captures, capture)
	}
	sort.SliceStable(captures, func(i, j int) bool {
		if !captures[i].StartedAt.Equal(captures[j].StartedAt) {
			return captures[i].StartedAt.After(captures[j].StartedAt)
		}
		return captures[i].ID > captures[j].ID
	})
	return captures, nil
}

// PcapPath returns the host path of a completed capture's pcap file.
func (m *CaptureManager) PcapPath(id string) (string, error) {
	capture, err := m.Get(id)
	if err != nil {
		return "", err
	}
	if capture.Running() {
		return "", ErrCaptureRunning
	}
	dir, err := m.captureDir()
	if err != nil {
		return "", err
	}
	path := filepath.Join(dir, id+".pcap")
	if stat, err := os.Stat(path); err != nil || stat.Size() == 0 {
		return "", ErrCaptureNoPcap
	}
	return path, nil
}

// Packets decodes up to limit packet summaries from a completed capture,
// optionally applying a Wireshark-style display filter.
func (m *CaptureManager) Packets(id string, limit int, displayFilter string) (*CapturePackets, error) {
	capture, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if capture.Running() {
		return nil, ErrCaptureRunning
	}
	path, err := m.PcapPath(id)
	if err != nil {
		return nil, err
	}
	if limit <= 0 {
		limit = 500
	}
	if limit > 5000 {
		limit = 5000
	}

	displayFilter = strings.TrimSpace(displayFilter)
	if displayFilter == "" {
		packets, err := DecodePcap(path, limit)
		if err != nil {
			return nil, err
		}
		total := capture.Packets
		if total < int64(len(packets)) {
			total = int64(len(packets))
		}
		return &CapturePackets{Capture: *capture, Packets: packets, Total: total, Matched: total}, nil
	}

	filter, err := ParseDisplayFilter(displayFilter)
	if err != nil {
		return nil, err
	}
	packets, total, matched, err := ScanPcapFiltered(path, filter, limit)
	if err != nil {
		return nil, err
	}
	return &CapturePackets{
		Capture: *capture,
		Packets: packets,
		Total:   total,
		Matched: matched,
		Filter:  displayFilter,
	}, nil
}

// Packet returns the full decoded detail for one 1-based frame number.
func (m *CaptureManager) Packet(id string, number int) (*PacketDetail, error) {
	capture, err := m.Get(id)
	if err != nil {
		return nil, err
	}
	if capture.Running() {
		return nil, ErrCaptureRunning
	}
	path, err := m.PcapPath(id)
	if err != nil {
		return nil, err
	}
	return DecodePcapPacket(path, number)
}

// Delete stops the capture if needed, then removes its metadata and files.
func (m *CaptureManager) Delete(ctx context.Context, id string) error {
	capture, err := m.Get(id)
	if err != nil {
		return err
	}
	if capture.Running() {
		_, _ = m.Stop(ctx, id)
	}

	dir, err := m.captureDir()
	if err != nil {
		return err
	}
	_ = os.Remove(filepath.Join(dir, id+".pcap"))
	_ = os.Remove(filepath.Join(dir, id+".pcap.tmp"))
	_ = os.Remove(filepath.Join(dir, id+".json"))

	cleanupCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
	_, _ = m.exec(cleanupCtx, capture.Sandbox, "sh", "-c", captureCleanupScript, "sh", id)
	cancel()
	return nil
}

func (m *CaptureManager) writeCapture(capture *Capture) error {
	dir, err := m.captureDir()
	if err != nil {
		return err
	}
	data, err := json.MarshalIndent(capture, "", "  ")
	if err != nil {
		return err
	}
	tmp := filepath.Join(dir, fmt.Sprintf("%s.%d.tmp", capture.ID, time.Now().UnixNano()))
	if err := os.WriteFile(tmp, data, 0600); err != nil {
		return err
	}
	if err := os.Rename(tmp, filepath.Join(dir, capture.ID+".json")); err != nil {
		_ = os.Remove(tmp)
		return err
	}
	return nil
}

// downloadCaptureFile streams the sandbox-side pcap to dest. It writes to a
// file directly so large captures never have to fit in memory.
func downloadCaptureFile(ctx context.Context, sandboxName, id, dest string) error {
	if err := validateCaptureID(id); err != nil {
		return err
	}
	backend := sandbox.DetectBackend()
	args := []string{"exec"}
	if !backend.IsSBX() {
		args = append(args, "--privileged")
	}
	args = append(args, "-u", "root", sandboxName, "cat", captureSandboxDir+"/"+id+".pcap")

	cmd := exec.CommandContext(ctx, backend.Binary, backend.Args(args...)...)
	file, err := os.OpenFile(dest, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return fmt.Errorf("failed to create capture file: %w", err)
	}
	var stderr bytes.Buffer
	cmd.Stdout = file
	cmd.Stderr = &stderr

	if err := cmd.Run(); err != nil {
		_ = file.Close()
		_ = os.Remove(dest)
		if ctx.Err() != nil {
			return fmt.Errorf("timed out downloading capture %s: %w", id, ctx.Err())
		}
		return sandbox.CommandError(fmt.Sprintf("failed to download capture %s", id), err, stderr.Bytes())
	}
	if err := file.Close(); err != nil {
		return err
	}
	return nil
}
