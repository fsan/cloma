package netmon

import (
	"bufio"
	"bytes"
	"regexp"
	"strconv"
	"strings"
)

var (
	ssProcessRe   = regexp.MustCompile(`\("([^"]*)",pid=(\d+)`)
	ssUIDRe       = regexp.MustCompile(`\buid:(\d+)`)
	ssInodeRe     = regexp.MustCompile(`\bino:(\d+)`)
	ssBytesSentRe = regexp.MustCompile(`\bbytes_sent:(\d+)`)
	ssBytesRecvRe = regexp.MustCompile(`\bbytes_received:(\d+)`)
)

// parseSSOutput parses the output of `ss -H -tunapei` (and tolerates older
// versions that omit some of the columns). Continuation lines produced by
// `ss -i` carry the byte counters and are attached to the preceding socket.
func parseSSOutput(data []byte) ([]Socket, error) {
	var sockets []Socket
	current := -1

	scanner := bufio.NewScanner(bytes.NewReader(data))
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	for scanner.Scan() {
		line := scanner.Text()
		if strings.TrimSpace(line) == "" {
			continue
		}
		// `ss -i` prints statistics for the previous socket on an indented
		// continuation line.
		if line[0] == ' ' || line[0] == '\t' {
			if current >= 0 {
				applySSDetails(&sockets[current], line)
			}
			continue
		}

		fields := strings.Fields(line)
		if len(fields) < 6 {
			current = -1
			continue
		}
		proto := normalizeProto(fields[0])
		if proto == "" {
			// Header line ("Netid State ...") or unsupported protocol.
			current = -1
			continue
		}
		local, ok := parseSSEndpoint(fields[4])
		if !ok {
			current = -1
			continue
		}
		remote, _ := parseSSEndpoint(fields[5])

		sock := Socket{
			Protocol: proto,
			State:    normalizeSSState(fields[1]),
			Local:    local,
			Remote:   remote,
		}
		applySSDetails(&sock, strings.Join(fields[6:], " "))
		sockets = append(sockets, sock)
		current = len(sockets) - 1
	}
	if err := scanner.Err(); err != nil {
		return nil, err
	}
	return sockets, nil
}

// normalizeProto maps an ss netid to "tcp", "udp", or "" (unsupported).
func normalizeProto(netid string) string {
	switch strings.ToLower(netid) {
	case "tcp", "tcp6":
		return "tcp"
	case "udp", "udp6":
		return "udp"
	default:
		return ""
	}
}

// normalizeSSState converts ss's compact state names into the same
// underscored names the /proc parser produces.
func normalizeSSState(state string) string {
	switch state {
	case "ESTAB":
		return "ESTABLISHED"
	case "UNCONN":
		return "UNCONN"
	case "LISTEN":
		return "LISTEN"
	default:
		return strings.ReplaceAll(state, "-", "_")
	}
}

// parseSSEndpoint parses an ss address column such as "127.0.0.1:22",
// "[::1]:3080", "*:443", or "fe80::1%eth0:53".
func parseSSEndpoint(s string) (Endpoint, bool) {
	s = strings.TrimSpace(s)
	if s == "" {
		return Endpoint{}, false
	}

	var host, portStr string
	if strings.HasPrefix(s, "[") {
		end := strings.LastIndex(s, "]")
		if end < 0 {
			return Endpoint{}, false
		}
		host = s[1:end]
		rest := s[end+1:]
		if !strings.HasPrefix(rest, ":") {
			return Endpoint{}, false
		}
		portStr = rest[1:]
	} else {
		// Unbracketed addresses: the port is after the last colon, so IPv6
		// addresses like "::1:3080" still parse.
		i := strings.LastIndex(s, ":")
		if i < 0 {
			return Endpoint{}, false
		}
		host, portStr = s[:i], s[i+1:]
	}

	// Strip a zone suffix ("%eth0") and stray brackets.
	if i := strings.IndexByte(host, '%'); i >= 0 {
		host = host[:i]
	}
	host = strings.Trim(host, "[]")
	if host == "*" {
		host = ""
	}

	port := 0
	if portStr != "*" && portStr != "" {
		p, err := strconv.Atoi(portStr)
		if err != nil {
			return Endpoint{}, false
		}
		port = p
	}
	return Endpoint{Host: host, Port: port}, true
}

// applySSDetails extracts the process, uid, inode and byte counters from the
// remainder of an ss line (or an ss -i continuation line).
func applySSDetails(sock *Socket, details string) {
	if sock == nil || details == "" {
		return
	}
	if m := ssProcessRe.FindStringSubmatch(details); m != nil {
		sock.Process = m[1]
		if pid, err := strconv.Atoi(m[2]); err == nil {
			sock.PID = pid
		}
	}
	if m := ssUIDRe.FindStringSubmatch(details); m != nil {
		if uid, err := strconv.Atoi(m[1]); err == nil {
			sock.UID = uid
		}
	}
	if m := ssInodeRe.FindStringSubmatch(details); m != nil {
		sock.Inode = m[1]
	}
	if m := ssBytesSentRe.FindStringSubmatch(details); m != nil {
		if n, err := strconv.ParseUint(m[1], 10, 64); err == nil {
			sock.BytesSent = n
		}
	}
	if m := ssBytesRecvRe.FindStringSubmatch(details); m != nil {
		if n, err := strconv.ParseUint(m[1], 10, 64); err == nil {
			sock.BytesRecv = n
		}
	}
}
