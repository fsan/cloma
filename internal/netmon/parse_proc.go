package netmon

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"encoding/hex"
	"net"
	"strconv"
	"strings"
)

// procInfo maps a socket inode to the process that owns it.
type procInfo struct {
	PID     int
	Process string
}

// parseProcSnapshot parses the fallback collector output, which is a
// concatenation of /proc/net/{tcp,tcp6,udp,udp6} files, a socket-inode to
// process map, and the routing table. Its markers are emitted by the
// embedded collector script.
func parseProcSnapshot(data []byte) (Snapshot, error) {
	snapshot := Snapshot{Source: "proc"}
	sockets := make([]Socket, 0)
	procs := make(map[string]procInfo)
	var routeLines []string
	var procSection string

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		trimmed := strings.TrimSpace(line)

		if strings.HasPrefix(trimmed, "#") {
			switch {
			case strings.HasPrefix(trimmed, "#PROC "):
				procSection = strings.TrimSpace(strings.TrimPrefix(trimmed, "#PROC "))
				continue
			case trimmed == "#PROCS":
				procSection = "procs"
				continue
			case trimmed == "#ROUTE":
				procSection = "route"
				continue
			case strings.HasPrefix(trimmed, "#GATEWAY"):
				procSection = ""
				if gw := gatewayFromRouteLine(strings.TrimSpace(strings.TrimPrefix(trimmed, "#GATEWAY"))); gw != "" {
					snapshot.Gateway = gw
				}
				continue
			case strings.HasPrefix(trimmed, "#SOURCE"):
				procSection = ""
				continue
			}
		}

		switch procSection {
		case "procs":
			if trimmed == "" {
				continue
			}
			parts := strings.SplitN(line, "\t", 3)
			if len(parts) < 2 {
				continue
			}
			pid, err := strconv.Atoi(strings.TrimSpace(parts[1]))
			if err != nil {
				continue
			}
			comm := ""
			if len(parts) == 3 {
				comm = strings.TrimSpace(parts[2])
			}
			inode := strings.TrimSpace(parts[0])
			if inode == "" || inode == "0" {
				continue
			}
			if _, exists := procs[inode]; !exists {
				procs[inode] = procInfo{PID: pid, Process: comm}
			}
		case "route":
			if trimmed != "" {
				routeLines = append(routeLines, trimmed)
			}
		case "tcp", "tcp6", "udp", "udp6":
			if trimmed == "" || strings.HasPrefix(trimmed, "sl") {
				continue
			}
			sock, ok := parseProcSocketLine(procSection, trimmed)
			if ok {
				sockets = append(sockets, sock)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return snapshot, err
	}

	if snapshot.Gateway == "" {
		snapshot.Gateway = gatewayFromProcRoute(routeLines)
	}

	for i := range sockets {
		if info, ok := procs[sockets[i].Inode]; ok {
			sockets[i].PID = info.PID
			sockets[i].Process = info.Process
		}
	}
	snapshot.Sockets = sockets
	return snapshot, nil
}

// parseProcSocketLine parses one row of /proc/net/{tcp,udp}.
//
// Columns: sl local_address rem_address st tx_queue:rx_queue tr:tm->when
// retrnsmt uid timeout inode ...
func parseProcSocketLine(section, line string) (Socket, bool) {
	fields := strings.Fields(line)
	if len(fields) < 10 {
		return Socket{}, false
	}

	ipv6 := strings.HasSuffix(section, "6")
	proto := strings.TrimSuffix(section, "6")
	if proto != "tcp" && proto != "udp" {
		return Socket{}, false
	}

	local, ok := decodeProcEndpoint(fields[1], ipv6)
	if !ok {
		return Socket{}, false
	}
	remote, _ := decodeProcEndpoint(fields[2], ipv6)

	state := procStateName(fields[3], proto)
	uid, _ := strconv.Atoi(fields[7])
	inode := fields[9]
	if inode == "0" {
		inode = ""
	}

	return Socket{
		Protocol: proto,
		State:    state,
		Local:    local,
		Remote:   remote,
		UID:      uid,
		Inode:    inode,
	}, true
}

// decodeProcEndpoint decodes the "ADDR:PORT" hex form used by /proc/net.
func decodeProcEndpoint(address string, ipv6 bool) (Endpoint, bool) {
	parts := strings.SplitN(address, ":", 2)
	if len(parts) != 2 {
		return Endpoint{}, false
	}
	port64, err := strconv.ParseUint(parts[1], 16, 16)
	if err != nil {
		return Endpoint{}, false
	}

	raw, err := hex.DecodeString(parts[0])
	if err != nil {
		return Endpoint{}, false
	}

	var host string
	if ipv6 {
		if len(raw) != 16 {
			return Endpoint{}, false
		}
		// Each 32-bit word is stored in host (little-endian) byte order.
		out := make([]byte, 16)
		for i := 0; i < 4; i++ {
			word := binary.LittleEndian.Uint32(raw[i*4 : i*4+4])
			binary.BigEndian.PutUint32(out[i*4:], word)
		}
		host = net.IP(out).String()
	} else {
		if len(raw) != 4 {
			return Endpoint{}, false
		}
		host = net.IPv4(raw[3], raw[2], raw[1], raw[0]).String()
	}

	return Endpoint{Host: host, Port: int(port64)}, true
}

// procStateName maps the kernel's two-digit TCP state to a readable name.
func procStateName(hexState, proto string) string {
	state := strings.ToUpper(strings.TrimSpace(hexState))
	if proto == "udp" {
		switch state {
		case "07":
			return "UNCONN"
		case "01":
			return "ESTABLISHED"
		default:
			return "UNCONN"
		}
	}
	switch state {
	case "01":
		return "ESTABLISHED"
	case "02":
		return "SYN_SENT"
	case "03":
		return "SYN_RECV"
	case "04":
		return "FIN_WAIT1"
	case "05":
		return "FIN_WAIT2"
	case "06":
		return "TIME_WAIT"
	case "07":
		return "CLOSE"
	case "08":
		return "CLOSE_WAIT"
	case "09":
		return "LAST_ACK"
	case "0A":
		return "LISTEN"
	case "0B":
		return "CLOSING"
	case "0C":
		return "NEW_SYN_RECV"
	default:
		return state
	}
}

// gatewayFromRouteLine extracts the gateway from a line printed by
// `ip route show default` ("default via 192.168.64.1 dev eth0 ...").
func gatewayFromRouteLine(line string) string {
	fields := strings.Fields(line)
	for i, field := range fields {
		if field == "via" && i+1 < len(fields) {
			if ip := net.ParseIP(strings.Trim(fields[i+1], "[]")); ip != nil {
				return ip.String()
			}
		}
	}
	return ""
}

// gatewayFromProcRoute extracts the default gateway from /proc/net/route.
func gatewayFromProcRoute(lines []string) string {
	for _, line := range lines {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		if fields[1] != "00000000" {
			continue
		}
		raw, err := hex.DecodeString(fields[2])
		if err != nil || len(raw) != 4 {
			continue
		}
		return net.IPv4(raw[3], raw[2], raw[1], raw[0]).String()
	}
	return ""
}
