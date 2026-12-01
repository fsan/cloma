package netmon

import (
	"bufio"
	"bytes"
	"strings"
)

// ParseSnapshot parses the collector script's output: a "#SOURCE" marker
// followed by either ss or /proc/net data, plus optional route metadata.
func ParseSnapshot(data []byte) (Snapshot, error) {
	source := detectSource(data)
	switch source {
	case "proc":
		return parseProcSnapshot(data)
	case "ss":
		sockets, err := parseSSOutput(data)
		snapshot := Snapshot{Sockets: sockets, Source: "ss"}
		if err == nil {
			snapshot.Gateway = parseGateway(data)
		}
		return snapshot, err
	default:
		// No marker: if the content looks like /proc/net, parse it as such;
		// otherwise treat it as ss output for tolerant testing.
		if bytes.Contains(data, []byte("#PROC ")) || bytes.Contains(data, []byte("local_address rem_address")) {
			return parseProcSnapshot(data)
		}
		sockets, err := parseSSOutput(data)
		return Snapshot{Sockets: sockets, Source: "ss"}, err
	}
}

// detectSource returns the source named by the first "#SOURCE" marker.
func detectSource(data []byte) string {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if strings.HasPrefix(line, "#SOURCE ") {
			return strings.TrimSpace(strings.TrimPrefix(line, "#SOURCE "))
		}
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
	}
	return ""
}

// parseGateway extracts the gateway from the collector's "#GATEWAY" line or,
// when `ip` is unavailable, from the appended /proc/net/route table.
func parseGateway(data []byte) string {
	if gateway := gatewayFromRouteLine(strings.TrimSpace(strings.TrimPrefix(firstLineWithPrefix(data, "#GATEWAY"), "#GATEWAY"))); gateway != "" {
		return gateway
	}

	var route []string
	inRoute := false
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)
		switch {
		case trimmed == "#ROUTE":
			inRoute = true
		case strings.HasPrefix(trimmed, "#"):
			inRoute = false
		case inRoute && trimmed != "":
			route = append(route, trimmed)
		}
	}
	return gatewayFromProcRoute(route)
}

// firstLineWithPrefix returns the first line starting with prefix, or "".
func firstLineWithPrefix(data []byte, prefix string) string {
	scanner := bufio.NewScanner(bytes.NewReader(data))
	for scanner.Scan() {
		line := scanner.Text()
		if strings.HasPrefix(strings.TrimSpace(line), prefix) {
			return strings.TrimSpace(line)
		}
	}
	return ""
}
