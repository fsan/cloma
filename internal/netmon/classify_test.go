package netmon

import (
	"testing"
	"time"
)

func TestClassifyDirection(t *testing.T) {
	listeners := listenerPorts([]Socket{
		{Protocol: "tcp", State: "LISTEN", Local: Endpoint{Host: "0.0.0.0", Port: 3080}},
	})

	tests := []struct {
		name string
		sock Socket
		want Direction
	}{
		{
			name: "listener",
			sock: Socket{Protocol: "tcp", State: "LISTEN", Local: Endpoint{Host: "0.0.0.0", Port: 3080}},
			want: DirectionListen,
		},
		{
			name: "accepted inbound",
			sock: Socket{
				Protocol: "tcp", State: "ESTABLISHED",
				Local:  Endpoint{Host: "192.168.0.10", Port: 3080},
				Remote: Endpoint{Host: "192.168.0.1", Port: 50122},
			},
			want: DirectionInbound,
		},
		{
			name: "outbound",
			sock: Socket{
				Protocol: "tcp", State: "ESTABLISHED",
				Local:  Endpoint{Host: "192.168.0.10", Port: 52134},
				Remote: Endpoint{Host: "1.2.3.4", Port: 443},
			},
			want: DirectionOutbound,
		},
		{
			name: "loopback relay",
			sock: Socket{
				Protocol: "tcp", State: "ESTABLISHED",
				Local:  Endpoint{Host: "127.0.0.1", Port: 52134},
				Remote: Endpoint{Host: "127.0.0.1", Port: 11434},
			},
			want: DirectionLoopback,
		},
		{
			name: "bound udp socket",
			sock: Socket{
				Protocol: "udp", State: "UNCONN",
				Local:  Endpoint{Host: "0.0.0.0", Port: 68},
				Remote: Endpoint{},
			},
			want: DirectionListen,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := classifyDirection(tt.sock, listeners); got != tt.want {
				t.Fatalf("classifyDirection() = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestAnnotateHost(t *testing.T) {
	tests := []struct {
		remote  Endpoint
		gateway string
		want    string
	}{
		{Endpoint{Host: "192.168.0.1", Port: 11434}, "192.168.0.1", "host.docker.internal"},
		{Endpoint{Host: "127.0.0.1", Port: 11434}, "192.168.0.1", "localhost"},
		{Endpoint{Host: "1.2.3.4", Port: 443}, "192.168.0.1", "1.2.3.4"},
		{Endpoint{Host: "", Port: 0}, "", ""},
	}
	for _, tt := range tests {
		if got := annotateHost(tt.remote, tt.gateway); got != tt.want {
			t.Errorf("annotateHost(%+v, %q) = %q, want %q", tt.remote, tt.gateway, got, tt.want)
		}
	}
}

func TestFlowsFromSnapshot(t *testing.T) {
	snapshot := Snapshot{
		Gateway: "192.168.0.1",
		Sockets: []Socket{
			{Protocol: "tcp", State: "LISTEN", Local: Endpoint{Host: "0.0.0.0", Port: 3080}, Inode: "1"},
			{
				Protocol: "tcp", State: "ESTABLISHED",
				Local:   Endpoint{Host: "192.168.0.10", Port: 52134},
				Remote:  Endpoint{Host: "192.168.0.1", Port: 11434},
				Process: "curl", PID: 42, Inode: "2", BytesSent: 10, BytesRecv: 20,
			},
		},
	}
	now := time.Unix(1700000000, 0)
	flows := flowsFromSnapshot("cloma-demo", snapshot, now)
	if len(flows) != 2 {
		t.Fatalf("got %d flows, want 2", len(flows))
	}

	listen := flows[0]
	if listen.Direction != DirectionListen || listen.Service != "dsh" {
		t.Errorf("listener flow = %+v, want listen/dsh", listen)
	}

	out := flows[1]
	if out.Direction != DirectionOutbound {
		t.Errorf("direction = %q, want outbound", out.Direction)
	}
	if out.Host != "host.docker.internal" {
		t.Errorf("host = %q, want host.docker.internal", out.Host)
	}
	if out.Service != "ollama" {
		t.Errorf("service = %q, want ollama", out.Service)
	}
	if !out.FirstSeen.Equal(now) || !out.LastSeen.Equal(now) {
		t.Errorf("timestamps not set: %+v", out)
	}
	if out.BytesSent != 10 || out.BytesRecv != 20 {
		t.Errorf("bytes = %d/%d", out.BytesSent, out.BytesRecv)
	}
}
