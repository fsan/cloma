package netmon

import (
	"encoding/binary"
	"errors"
	"strings"
	"testing"
	"time"
)

func tcpSegmentWithPayload(srcPort, dstPort uint16, flags byte, payload []byte) []byte {
	return append(tcpSegment(srcPort, dstPort, flags), payload...)
}

func udpDatagramWithPayload(srcPort, dstPort uint16, payload []byte) []byte {
	datagram := make([]byte, 8)
	binary.BigEndian.PutUint16(datagram[0:2], srcPort)
	binary.BigEndian.PutUint16(datagram[2:4], dstPort)
	binary.BigEndian.PutUint16(datagram[4:6], uint16(8+len(payload)))
	return append(datagram, payload...)
}

func dnsQueryPayload() []byte {
	b := []byte{0x12, 0x34, 0x01, 0x00, 0, 1, 0, 0, 0, 0, 0, 0}
	b = append(b, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e')
	b = append(b, 3, 'c', 'o', 'm', 0)
	b = append(b, 0, 1, 0, 1)
	return b
}

func dnsResponsePayload() []byte {
	b := []byte{0x12, 0x34, 0x81, 0x80, 0, 1, 0, 1, 0, 0, 0, 0}
	b = append(b, 7, 'e', 'x', 'a', 'm', 'p', 'l', 'e')
	b = append(b, 3, 'c', 'o', 'm', 0)
	b = append(b, 0, 1, 0, 1)
	b = append(b, 0xc0, 0x0c, 0, 1, 0, 1, 0, 0, 0, 60, 0, 4, 93, 184, 216, 34)
	return b
}

func tlsClientHelloPayload(host string) []byte {
	name := []byte(host)
	sniData := []byte{0, byte(len(name) + 3), 0, byte(len(name) >> 8), byte(len(name))}
	sniData = append(sniData, name...)
	ext := []byte{0, 0, byte(len(sniData) >> 8), byte(len(sniData))}
	ext = append(ext, sniData...)

	hello := []byte{0x03, 0x03}
	hello = append(hello, make([]byte, 32)...)
	hello = append(hello, 0)                // session id length
	hello = append(hello, 0, 2, 0x00, 0x2f) // cipher suites
	hello = append(hello, 1, 0)             // compression methods
	hello = append(hello, byte(len(ext)>>8), byte(len(ext)))
	hello = append(hello, ext...)

	handshake := []byte{1, byte(len(hello) >> 16), byte(len(hello) >> 8), byte(len(hello))}
	handshake = append(handshake, hello...)
	record := []byte{0x16, 0x03, 0x01, byte(len(handshake) >> 8), byte(len(handshake))}
	return append(record, handshake...)
}

func decodeFrame(t *testing.T, frame []byte) PacketDetail {
	t.Helper()
	return decodePacketDetail(1, frame, 1, time.Unix(1700000000, 0), len(frame))
}

func TestDecodePacketDetailHTTP(t *testing.T) {
	payload := []byte("GET /hello HTTP/1.1\r\nHost: example.com\r\nUser-Agent: cloma-test\r\n\r\nhello body")
	frame := ethernetFrame(0x0800,
		ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2},
			tcpSegmentWithPayload(12345, 80, 0x18, payload)))
	detail := decodeFrame(t, frame)

	if detail.Packet.Protocol != "HTTP" || detail.Packet.Info != "GET /hello" {
		t.Fatalf("packet = %s %q", detail.Packet.Protocol, detail.Packet.Info)
	}
	if detail.Packet.Src != "10.0.0.1" || detail.Packet.Dst != "10.0.0.2" {
		t.Errorf("endpoints = %s -> %s", detail.Packet.Src, detail.Packet.Dst)
	}
	if detail.Packet.SrcPort != 12345 || detail.Packet.DstPort != 80 {
		t.Errorf("ports = %d -> %d", detail.Packet.SrcPort, detail.Packet.DstPort)
	}
	if detail.Hex == "" || len(detail.Hex) != len(frame)*2 {
		t.Errorf("hex length = %d, want %d", len(detail.Hex), len(frame)*2)
	}

	checkField(t, detail, "http.request.method", "GET")
	checkField(t, detail, "http.request.uri", "/hello")
	checkField(t, detail, "http.host", "example.com")
	checkFieldIP(t, detail, "ip.src", "10.0.0.1")
	checkFieldNumber(t, detail, "tcp.dstport", 80)

	filter, err := ParseDisplayFilter(`http.request.method == "GET" and http.host == "example.com"`)
	if err != nil {
		t.Fatalf("ParseDisplayFilter: %v", err)
	}
	if !filter.Match(detail.Fields) {
		t.Fatalf("HTTP filter did not match")
	}
	if !hasLayer(detail, "http") || !hasLayer(detail, "tcp") || !hasLayer(detail, "ip") {
		t.Errorf("missing layers in %+v", layerShorts(detail))
	}
}

func TestDecodePacketDetailDNS(t *testing.T) {
	frame := ethernetFrame(0x0800,
		ipv4Packet(17, [4]byte{10, 0, 0, 1}, [4]byte{8, 8, 8, 8},
			udpDatagramWithPayload(54321, 53, dnsQueryPayload())))
	detail := decodeFrame(t, frame)
	if detail.Packet.Protocol != "DNS" || !strings.Contains(detail.Packet.Info, "example.com") {
		t.Fatalf("packet = %s %q", detail.Packet.Protocol, detail.Packet.Info)
	}
	checkField(t, detail, "dns.qry.name", "example.com")
	checkFieldNumber(t, detail, "dns.qry.type", 1)

	filter, _ := ParseDisplayFilter(`dns.qry.name == "example.com"`)
	if !filter.Match(detail.Fields) {
		t.Fatalf("DNS filter did not match")
	}
}

func TestDecodePacketDetailDNSResponse(t *testing.T) {
	frame := ethernetFrame(0x0800,
		ipv4Packet(17, [4]byte{8, 8, 8, 8}, [4]byte{10, 0, 0, 1},
			udpDatagramWithPayload(53, 54321, dnsResponsePayload())))
	detail := decodeFrame(t, frame)
	if detail.Packet.Protocol != "DNS" {
		t.Fatalf("protocol = %s", detail.Packet.Protocol)
	}
	checkFieldIP(t, detail, "dns.a", "93.184.216.34")
	filter, _ := ParseDisplayFilter(`dns.a == 93.184.216.34`)
	if !filter.Match(detail.Fields) {
		t.Fatalf("DNS answer filter did not match")
	}
}

func TestDecodePacketDetailTLS(t *testing.T) {
	payload := tlsClientHelloPayload("example.com")
	frame := ethernetFrame(0x0800,
		ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{1, 2, 3, 4},
			tcpSegmentWithPayload(50000, 443, 0x18, payload)))
	detail := decodeFrame(t, frame)
	if detail.Packet.Protocol != "TLS" || !strings.Contains(detail.Packet.Info, "Client Hello") {
		t.Fatalf("packet = %s %q", detail.Packet.Protocol, detail.Packet.Info)
	}
	checkField(t, detail, "tls.handshake.extensions_server_name", "example.com")
	filter, _ := ParseDisplayFilter(`tls.handshake.extensions_server_name == "example.com"`)
	if !filter.Match(detail.Fields) {
		t.Fatalf("TLS SNI filter did not match")
	}
}

func TestDecodePacketDetailIPAliases(t *testing.T) {
	frame := ethernetFrame(0x0800,
		ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2},
			tcpSegmentWithPayload(12345, 443, 0x02, nil)))
	detail := decodeFrame(t, frame)
	values := detail.Fields["ip.addr"]
	if len(values) != 2 {
		t.Fatalf("ip.addr values = %d, want 2", len(values))
	}
	ports := detail.Fields["tcp.port"]
	if len(ports) != 2 {
		t.Fatalf("tcp.port values = %d, want 2", len(ports))
	}
	checkFieldNumber(t, detail, "tcp", 1)
}

func TestDecodePcapPacketAndFilter(t *testing.T) {
	builder := newPcapBuilder(1, binary.LittleEndian)
	httpFrame := ethernetFrame(0x0800,
		ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2},
			tcpSegmentWithPayload(12345, 80, 0x18, []byte("GET / HTTP/1.1\r\nHost: a.test\r\n\r\n"))))
	dnsFrame := ethernetFrame(0x0800,
		ipv4Packet(17, [4]byte{10, 0, 0, 1}, [4]byte{8, 8, 8, 8},
			udpDatagramWithPayload(54321, 53, dnsQueryPayload())))
	tlsFrame := ethernetFrame(0x0800,
		ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{1, 2, 3, 4},
			tcpSegmentWithPayload(50000, 443, 0x18, tlsClientHelloPayload("example.com"))))
	builder.add(1700000000, 0, httpFrame)
	builder.add(1700000001, 0, dnsFrame)
	builder.add(1700000002, 0, tlsFrame)
	path := builder.writeTo(t)

	detail, err := DecodePcapPacket(path, 1)
	if err != nil {
		t.Fatalf("DecodePcapPacket: %v", err)
	}
	if detail.Packet.Protocol != "HTTP" || detail.Packet.Index != 1 {
		t.Fatalf("detail = %+v", detail.Packet)
	}
	if _, err := DecodePcapPacket(path, 4); !errors.Is(err, ErrPacketNotFound) {
		t.Errorf("packet 4 error = %v, want ErrPacketNotFound", err)
	}

	filter, err := ParseDisplayFilter(`dns or http.host == "a.test"`)
	if err != nil {
		t.Fatalf("ParseDisplayFilter: %v", err)
	}
	packets, total, matched, err := ScanPcapFiltered(path, filter, 10)
	if err != nil {
		t.Fatalf("ScanPcapFiltered: %v", err)
	}
	if total != 3 || matched != 2 || len(packets) != 2 {
		t.Fatalf("filtered = total %d matched %d packets %d", total, matched, len(packets))
	}
	if packets[0].Protocol != "HTTP" || packets[1].Protocol != "DNS" {
		t.Errorf("filtered protocols = %s, %s", packets[0].Protocol, packets[1].Protocol)
	}

	tlsFilter, _ := ParseDisplayFilter(`tls.handshake.extensions_server_name contains "example"`)
	tlsPackets, _, matched, err := ScanPcapFiltered(path, tlsFilter, 10)
	if err != nil {
		t.Fatalf("TLS filter: %v", err)
	}
	if matched != 1 || len(tlsPackets) != 1 || tlsPackets[0].Protocol != "TLS" {
		t.Fatalf("TLS filtered = %+v", tlsPackets)
	}
}

func checkField(t *testing.T, detail PacketDetail, field, want string) {
	t.Helper()
	values := detail.Fields[field]
	if len(values) == 0 {
		t.Errorf("field %s missing", field)
		return
	}
	if values[0].str != want {
		t.Errorf("field %s = %q, want %q", field, values[0].str, want)
	}
}

func checkFieldIP(t *testing.T, detail PacketDetail, field, want string) {
	t.Helper()
	values := detail.Fields[field]
	if len(values) == 0 {
		t.Errorf("field %s missing", field)
		return
	}
	if got := values[0].ip.String(); got != want {
		t.Errorf("field %s = %q, want %q", field, got, want)
	}
}

func checkFieldNumber(t *testing.T, detail PacketDetail, field string, want int64) {
	t.Helper()
	values := detail.Fields[field]
	if len(values) == 0 {
		t.Errorf("field %s missing", field)
		return
	}
	if values[0].num != want {
		t.Errorf("field %s = %d, want %d", field, values[0].num, want)
	}
}

func hasLayer(detail PacketDetail, short string) bool {
	for _, layer := range detail.Layers {
		if layer.Short == short {
			return true
		}
	}
	return false
}

func layerShorts(detail PacketDetail) []string {
	out := make([]string, 0, len(detail.Layers))
	for _, layer := range detail.Layers {
		out = append(out, layer.Short)
	}
	return out
}
