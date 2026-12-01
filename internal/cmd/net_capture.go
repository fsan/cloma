package cmd

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"os/signal"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"text/tabwriter"
	"time"

	"github.com/fsan/cloma/internal/netmon"
	"github.com/spf13/cobra"
)

var (
	captureFilter        string
	captureInterface     string
	captureSnaplen       int
	captureAll           bool
	captureLimit         int
	captureDisplayFilter string
	captureOutput        string
	captureForce         bool
)

var netCaptureCmd = &cobra.Command{
	Use:   "capture",
	Short: "Record sandbox packets to pcap files",
	Long: `Record network packets from one or more sandboxes with tcpdump.

Captures run detached inside the sandbox, so they keep recording after the
command that started them exits (and after a serve process restarts). Each
sandbox produces its own pcap file. Use "stop" to finish a capture, then
"download" to get a pcap you can open in Wireshark, or "packets" for a decoded
packet list.

Captures are stored in ~/.cloma/net/captures by default; the web UI at
"cloma net serve" can also start, stop, preview and download them.

Subcommands:
  start     Start a capture in one or more sandboxes.
  stop      Stop one or more captures by id (or --all).
  list      List captures.
  packets   Show a decoded packet list for a stopped capture.
  download  Copy a capture pcap to a local file.
  rm        Stop (if needed) and delete a capture and its pcap.`,
}

var netCaptureStartCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "start [sandbox...]",
	Short:         "Start capturing packets in one or more sandboxes",
	Long: `Start a detached tcpdump capture. Pass one or more sandbox names, or
--all to capture every running cloma sandbox.

tcpdump is installed on demand if the sandbox does not already have it (new
sandboxes get it during provisioning). --filter takes a standard BPF
expression, for example "tcp port 443" or "host 1.2.3.4". --interface
defaults to "any", which captures all VM interfaces including loopback.`,
	Example: `  cloma net capture start cloma-demo
  cloma net capture start cloma-a cloma-b --filter 'tcp port 443'
  cloma net capture start --all --filter 'udp port 53'`,
	RunE: runCaptureStart,
}

var netCaptureStopCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "stop [id...]",
	Short:         "Stop packet captures",
	Long: `Stop captures by id, or every running capture with --all. Stopping
downloads the pcap to the host and records its packet count.`,
	Example: `  cloma net capture stop cap-1700000000-aa11bb22
  cloma net capture stop --all`,
	RunE: runCaptureStop,
}

var netCaptureListCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "list",
	Aliases:       []string{"ls"},
	Short:         "List packet captures",
	RunE:          runCaptureList,
}

var netCapturePacketsCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "packets <id>",
	Short:         "Show a decoded packet list",
	Long: `Decode up to --limit packet summaries from a stopped capture.

--filter applies a Wireshark-style display filter over the whole capture, for
example 'tcp.port == 443', 'ip.addr == 10.0.0.0/8',
'http.request.method == "GET"' or 'dns.qry.name contains "example.com"'.

This is a lightweight Wireshark-style list (time, endpoints, protocol, length,
info). For the protocol tree and hex bytes use the web inspector; for full
dissection or stream following, download the pcap and open it in Wireshark.`,
	Example: `  cloma net capture packets cap-1700000000-aa11bb22
  cloma net capture packets cap-1700000000-aa11bb22 --limit 1000
  cloma net capture packets cap-1700000000-aa11bb22 --filter 'tcp.port == 443'`,
	Args: cobra.ExactArgs(1),
	RunE: runCapturePackets,
}

var netCaptureDownloadCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "download <id>",
	Short:         "Copy a capture pcap to a local file",
	Example: `  cloma net capture download cap-1700000000-aa11bb22
  cloma net capture download cap-1700000000-aa11bb22 -o flight.pcap`,
	Args: cobra.ExactArgs(1),
	RunE: runCaptureDownload,
}

var netCaptureRmCmd = &cobra.Command{
	SilenceUsage:  true,
	SilenceErrors: true,
	Use:           "rm <id...>",
	Short:         "Delete captures and their pcap files",
	Args:          cobra.MinimumNArgs(1),
	RunE:          runCaptureRm,
}

func init() {
	netCmd.AddCommand(netCaptureCmd)
	netCaptureCmd.AddCommand(
		netCaptureStartCmd, netCaptureStopCmd, netCaptureListCmd,
		netCapturePacketsCmd, netCaptureDownloadCmd, netCaptureRmCmd,
	)

	netCaptureStartCmd.Flags().StringVarP(&captureFilter, "filter", "f", "", "BPF filter expression (e.g. 'tcp port 443')")
	netCaptureStartCmd.Flags().StringVarP(&captureInterface, "interface", "i", "any", "Sandbox interface to capture ('any' includes eth0 and loopback)")
	netCaptureStartCmd.Flags().IntVar(&captureSnaplen, "snaplen", 0, "Per-packet capture length in bytes (0 = full packets)")
	netCaptureStartCmd.Flags().BoolVar(&captureAll, "all", false, "Start on every running cloma sandbox")

	netCaptureStopCmd.Flags().BoolVar(&captureAll, "all", false, "Stop every running capture")

	netCapturePacketsCmd.Flags().IntVar(&captureLimit, "limit", 500, "Maximum packets to decode (max 5000)")
	netCapturePacketsCmd.Flags().StringVar(&captureDisplayFilter, "filter", "", "Wireshark display filter (e.g. 'tcp.port == 443 and ip.addr == 10.0.0.1')")
	netCaptureDownloadCmd.Flags().StringVarP(&captureOutput, "output", "o", "", "Output file (default <id>.pcap)")
	netCaptureDownloadCmd.Flags().BoolVar(&captureForce, "force", false, "Overwrite an existing output file")
}

func captureManager() *netmon.CaptureManager {
	return netmon.NewCaptureManager()
}

func captureContext() (context.Context, context.CancelFunc) {
	return signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
}

func runCaptureStart(cmd *cobra.Command, args []string) error {
	ctx, cancel := captureContext()
	defer cancel()

	names := append([]string(nil), args...)
	if captureAll {
		statuses, err := (&netmon.SandboxSource{}).Sandboxes(ctx)
		if err != nil {
			return fmt.Errorf("failed to list sandboxes: %w", err)
		}
		for _, status := range statuses {
			if netmon.DefaultScope(status.Name) && netmon.IsRunning(status.Status) {
				names = append(names, status.Name)
			}
		}
	}
	names = netmonDedupe(names)
	if len(names) == 0 {
		return fmt.Errorf("name at least one sandbox, or use --all")
	}

	manager := captureManager()
	options := netmon.CaptureOptions{
		Filter:    captureFilter,
		Interface: captureInterface,
		Snaplen:   captureSnaplen,
	}
	captures := make([]netmon.Capture, 0, len(names))
	failures := 0

	for _, name := range names {
		capture, err := manager.Start(ctx, name, options)
		if capture != nil {
			captures = append(captures, *capture)
		}
		if err != nil {
			failures++
			if capture != nil {
				fmt.Fprintf(os.Stderr, "Warning: capture %s on %s failed: %v\n", capture.ID, name, err)
			} else {
				fmt.Fprintf(os.Stderr, "Warning: %s: %v\n", name, err)
			}
			continue
		}
		if !jsonOutput {
			fmt.Printf("Started %s on %s (interface: %s, filter: %s)\n",
				capture.ID, capture.Sandbox, capture.Interface, orDash(capture.Filter))
		}
	}

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(captures); err != nil {
			return err
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d capture(s) failed to start", failures)
	}
	return nil
}

func runCaptureStop(cmd *cobra.Command, args []string) error {
	ctx, cancel := captureContext()
	defer cancel()

	manager := captureManager()
	ids := make(map[string]bool)
	for _, id := range args {
		if id = strings.TrimSpace(id); id != "" {
			ids[id] = true
		}
	}
	if captureAll {
		captures, err := manager.List()
		if err != nil {
			return err
		}
		for _, capture := range captures {
			if capture.Running() {
				ids[capture.ID] = true
			}
		}
	}
	if len(ids) == 0 {
		return fmt.Errorf("name at least one capture id, or use --all")
	}
	ordered := make([]string, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}
	sort.Strings(ordered)

	stopped := make([]netmon.Capture, 0, len(ordered))
	failures := 0
	for _, id := range ordered {
		capture, err := manager.Stop(ctx, id)
		if capture != nil {
			stopped = append(stopped, *capture)
		}
		if err != nil {
			failures++
			fmt.Fprintf(os.Stderr, "Warning: %s: %v\n", id, err)
			continue
		}
		if !jsonOutput {
			fmt.Printf("Stopped %s (%s): %d packets, %s -> %s\n",
				capture.ID, capture.Sandbox, capture.Packets,
				netmon.FormatBytes(uint64(maxInt64(capture.Size, 0))), capture.File)
		}
		if capture.Error != "" {
			fmt.Fprintf(os.Stderr, "Warning: %s: %s\n", capture.ID, capture.Error)
		}
	}

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(stopped); err != nil {
			return err
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d capture(s) failed to stop", failures)
	}
	return nil
}

func runCaptureList(cmd *cobra.Command, args []string) error {
	captures, err := captureManager().List()
	if err != nil {
		return err
	}
	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(captures)
	}
	if len(captures) == 0 {
		fmt.Println("No packet captures.")
		return nil
	}

	writer := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "ID\tSANDBOX\tSTATUS\tSTARTED\tDURATION\tSIZE\tPACKETS\tFILTER")
	for _, capture := range captures {
		size, packets := "-", "-"
		if capture.Size > 0 {
			size = netmon.FormatBytes(uint64(capture.Size))
		}
		if capture.Status == netmon.CaptureCompleted || capture.Packets > 0 {
			packets = fmt.Sprintf("%d", capture.Packets)
		}
		started := capture.StartedAt.Local().Format("2006-01-02 15:04:05")
		fmt.Fprintf(writer, "%s\t%s\t%s\t%s\t%s\t%s\t%s\t%s\n",
			capture.ID, capture.Sandbox, capture.Status, started,
			formatCaptureDuration(capture), size, packets, orDash(capture.Filter))
	}
	return writer.Flush()
}

func runCapturePackets(cmd *cobra.Command, args []string) error {
	id := args[0]
	packets, err := captureManager().Packets(id, captureLimit, captureDisplayFilter)
	if err != nil {
		if errors.Is(err, netmon.ErrCaptureRunning) {
			return fmt.Errorf("capture %s is still running; stop it first with `cloma net capture stop %s`", id, id)
		}
		return err
	}
	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(packets)
	}

	if packets.Filter != "" {
		fmt.Printf("Capture %s (%s, %s): %d packet(s), %d matched filter %q, showing %d\n\n",
			packets.Capture.ID, packets.Capture.Sandbox, packets.Capture.Status,
			packets.Total, packets.Matched, packets.Filter, len(packets.Packets))
	} else {
		fmt.Printf("Capture %s (%s, %s): %d packet(s), showing %d\n\n",
			packets.Capture.ID, packets.Capture.Sandbox, packets.Capture.Status,
			packets.Total, len(packets.Packets))
	}
	if len(packets.Packets) == 0 {
		fmt.Println("No packets in this capture.")
		return nil
	}

	writer := tabwriter.NewWriter(os.Stdout, 0, 4, 2, ' ', 0)
	fmt.Fprintln(writer, "#\tTIME\tSOURCE\tDESTINATION\tPROTO\tLEN\tINFO")
	for _, packet := range packets.Packets {
		fmt.Fprintf(writer, "%d\t%s\t%s\t%s\t%s\t%d\t%s\n",
			packet.Index,
			packet.Time.Local().Format("15:04:05.000000"),
			packetEndpoint(packet.Src, packet.SrcPort),
			packetEndpoint(packet.Dst, packet.DstPort),
			packet.Protocol,
			packet.Length,
			packet.Info,
		)
	}
	return writer.Flush()
}

func runCaptureDownload(cmd *cobra.Command, args []string) error {
	id := args[0]
	source, err := captureManager().PcapPath(id)
	if err != nil {
		switch {
		case errors.Is(err, netmon.ErrCaptureRunning):
			return fmt.Errorf("capture %s is still running; stop it first with `cloma net capture stop %s`", id, id)
		case errors.Is(err, netmon.ErrCaptureNoPcap):
			return fmt.Errorf("capture %s has no pcap file", id)
		default:
			return err
		}
	}

	output := captureOutput
	if output == "" {
		output = id + ".pcap"
	}
	if stat, err := os.Stat(output); err == nil && stat.IsDir() {
		output = filepath.Join(output, id+".pcap")
	}
	if !captureForce {
		if _, err := os.Stat(output); err == nil {
			return fmt.Errorf("%s already exists (use --force to overwrite)", output)
		}
	}

	in, err := os.Open(source)
	if err != nil {
		return err
	}
	defer in.Close()
	out, err := os.OpenFile(output, os.O_CREATE|os.O_TRUNC|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	written, copyErr := io.Copy(out, in)
	closeErr := out.Close()
	if copyErr != nil {
		return copyErr
	}
	if closeErr != nil {
		return closeErr
	}

	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		return encoder.Encode(map[string]any{"id": id, "file": output, "size": written})
	}
	fmt.Printf("Wrote %s (%s). Open it with: wireshark %s\n", output, netmon.FormatBytes(uint64(written)), output)
	return nil
}

func runCaptureRm(cmd *cobra.Command, args []string) error {
	ctx, cancel := captureContext()
	defer cancel()

	manager := captureManager()
	var deleted []string
	failures := 0
	for _, id := range args {
		if err := manager.Delete(ctx, id); err != nil {
			failures++
			fmt.Fprintf(os.Stderr, "Warning: %s: %v\n", id, err)
			continue
		}
		deleted = append(deleted, id)
		if !jsonOutput {
			fmt.Printf("Deleted %s\n", id)
		}
	}
	if jsonOutput {
		encoder := json.NewEncoder(os.Stdout)
		encoder.SetIndent("", "  ")
		if err := encoder.Encode(deleted); err != nil {
			return err
		}
	}
	if failures > 0 {
		return fmt.Errorf("%d capture(s) failed to delete", failures)
	}
	return nil
}

func formatCaptureDuration(capture netmon.Capture) string {
	end := time.Now()
	if capture.StoppedAt != nil {
		end = *capture.StoppedAt
	}
	duration := end.Sub(capture.StartedAt)
	if duration < 0 {
		duration = 0
	}
	switch {
	case duration < time.Second:
		return duration.Round(time.Millisecond).String()
	case duration < time.Minute:
		return fmt.Sprintf("%ds", int(duration.Round(time.Second).Seconds()))
	case duration < time.Hour:
		return fmt.Sprintf("%dm%02ds", int(duration.Minutes()), int(duration.Seconds())%60)
	default:
		return fmt.Sprintf("%dh%02dm", int(duration.Hours()), int(duration.Minutes())%60)
	}
}

func packetEndpoint(host string, port int) string {
	if host == "" {
		host = "*"
	}
	if port == 0 {
		return host
	}
	if strings.Contains(host, ":") && !strings.HasPrefix(host, "[") {
		host = "[" + host + "]"
	}
	return fmt.Sprintf("%s:%d", host, port)
}

// netmonDedupe trims and removes duplicate sandbox names while preserving
// order.
func netmonDedupe(values []string) []string {
	seen := make(map[string]bool, len(values))
	out := make([]string, 0, len(values))
	for _, value := range values {
		value = strings.TrimSpace(value)
		if value == "" || seen[value] {
			continue
		}
		seen[value] = true
		out = append(out, value)
	}
	return out
}

func maxInt64(a, b int64) int64 {
	if a > b {
		return a
	}
	return b
}
