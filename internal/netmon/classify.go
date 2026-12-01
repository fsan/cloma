package netmon

import (
	"strconv"
	"time"
)

// flowFromSocket converts one raw socket observation into a display-ready
// flow. listeners is the set of "proto:port" pairs that are in the LISTEN
// state in the same snapshot, which is what distinguishes an accepted inbound
// connection from an outbound one.
func flowFromSocket(sandbox string, sock Socket, listeners map[string]bool, gateway string, now time.Time) Flow {
	direction := classifyDirection(sock, listeners)
	// The service is the remote port for outbound/loopback connections and
	// the local listener port for inbound connections and listeners.
	servicePort := sock.Remote.Port
	if direction == DirectionListen || direction == DirectionInbound {
		servicePort = sock.Local.Port
	}
	service := serviceForPort(servicePort)

	return Flow{
		ID:        sock.Key(),
		Sandbox:   sandbox,
		Direction: direction,
		Protocol:  sock.Protocol,
		Family:    sock.Family(),
		State:     sock.State,
		Local:     sock.Local,
		Remote:    sock.Remote,
		Process:   sock.Process,
		PID:       sock.PID,
		UID:       sock.UID,
		BytesSent: sock.BytesSent,
		BytesRecv: sock.BytesRecv,
		Service:   service,
		Host:      annotateHost(sock.Remote, gateway),
		FirstSeen: now,
		LastSeen:  now,
	}
}

// listenerPorts returns the "proto:port" identities of listening sockets.
func listenerPorts(sockets []Socket) map[string]bool {
	listeners := make(map[string]bool)
	for _, sock := range sockets {
		if isListener(sock) {
			listeners[listenKey(sock.Protocol, sock.Local.Port)] = true
		}
	}
	return listeners
}

func listenKey(proto string, port int) string {
	return proto + ":" + strconv.Itoa(port)
}

// isListener reports whether a socket is listening for inbound connections.
func isListener(sock Socket) bool {
	if sock.State == "LISTEN" {
		return true
	}
	// An unconnected UDP socket bound to a port has no peer; treat it as a
	// listener so the inbound surface is visible.
	return sock.Protocol == "udp" && sock.State == "UNCONN" && sock.Remote.IsUnspecified()
}

// classifyDirection decides whether a socket is inbound, outbound, a listener,
// or purely internal loopback traffic.
func classifyDirection(sock Socket, listeners map[string]bool) Direction {
	if isListener(sock) {
		return DirectionListen
	}
	if sock.Remote.IsUnspecified() {
		return DirectionListen
	}
	if sock.Local.IsLoopback() && sock.Remote.IsLoopback() {
		return DirectionLoopback
	}
	// A socket whose local end is a listening port was accepted by that
	// listener (the server side of an inbound connection).
	if sock.Protocol == "tcp" && listeners[listenKey(sock.Protocol, sock.Local.Port)] && !sock.Local.IsLoopback() {
		return DirectionInbound
	}
	if sock.Remote.IsLoopback() {
		return DirectionLoopback
	}
	return DirectionOutbound
}

// annotateHost labels a peer address with a friendlier name where the sandbox
// topology lets us infer one. External IPs are returned as-is; the policy log
// supplies hostnames for proxied traffic.
func annotateHost(remote Endpoint, gateway string) string {
	switch {
	case remote.IsUnspecified():
		return ""
	case remote.IsLoopback():
		return "localhost"
	case gateway != "" && remote.Host == gateway:
		return "host.docker.internal"
	default:
		return remote.Host
	}
}

// flowsFromSnapshot converts every socket in a snapshot into a flow.
func flowsFromSnapshot(sandbox string, snapshot Snapshot, now time.Time) []Flow {
	listeners := listenerPorts(snapshot.Sockets)
	flows := make([]Flow, 0, len(snapshot.Sockets))
	for _, sock := range snapshot.Sockets {
		flows = append(flows, flowFromSocket(sandbox, sock, listeners, snapshot.Gateway, now))
	}
	return flows
}
