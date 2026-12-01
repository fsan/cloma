package netmon

import (
	"bytes"
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type pcapBuilder struct {
	buf      bytes.Buffer
	order    binary.ByteOrder
	nano     bool
	linkType uint32
}

func newPcapBuilder(linkType uint32, order binary.ByteOrder) *pcapBuilder {
	b := &pcapBuilder{order: order, linkType: linkType}
	var magic [4]byte
	switch {
	case order == binary.LittleEndian && !b.nano:
		magic = [4]byte{0xd4, 0xc3, 0xb2, 0xa1}
	case order == binary.BigEndian && !b.nano:
		magic = [4]byte{0xa1, 0xb2, 0xc3, 0xd4}
	case order == binary.LittleEndian && b.nano:
		magic = [4]byte{0x4d, 0x3c, 0xb2, 0xa1}
	default:
		magic = [4]byte{0xa1, 0xb2, 0x3c, 0x4d}
	}
	b.buf.Write(magic[:])
	b.write(uint16(2), uint16(4), int32(0), uint32(0), uint32(262144), linkType)
	return b
}

func (b *pcapBuilder) write(values ...any) {
	for _, value := range values {
		_ = binary.Write(&b.buf, b.order, value)
	}
}

func (b *pcapBuilder) add(sec, frac uint32, data []byte) {
	b.write(sec, frac, uint32(len(data)), uint32(len(data)))
	b.buf.Write(data)
}

func (b *pcapBuilder) writeTo(t *testing.T) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "capture.pcap")
	if err := os.WriteFile(path, b.buf.Bytes(), 0600); err != nil {
		t.Fatalf("write pcap: %v", err)
	}
	return path
}

func ethernetFrame(etherType uint16, payload []byte) []byte {
	frame := make([]byte, 14, 14+len(payload))
	copy(frame[0:6], []byte{0x02, 0, 0, 0, 0, 0x02})
	copy(frame[6:12], []byte{0x02, 0, 0, 0, 0, 0x01})
	binary.BigEndian.PutUint16(frame[12:14], etherType)
	return append(frame, payload...)
}

func vlanFrame(innerType uint16, payload []byte) []byte {
	frame := make([]byte, 18, 18+len(payload))
	copy(frame[6:12], []byte{0x02, 0, 0, 0, 0, 0x01})
	binary.BigEndian.PutUint16(frame[12:14], 0x8100)
	binary.BigEndian.PutUint16(frame[14:16], 42)
	binary.BigEndian.PutUint16(frame[16:18], innerType)
	return append(frame, payload...)
}

func ipv4Packet(proto byte, src, dst [4]byte, payload []byte) []byte {
	packet := make([]byte, 20, 20+len(payload))
	packet[0] = 0x45
	binary.BigEndian.PutUint16(packet[2:4], uint16(20+len(payload)))
	packet[8] = 64
	packet[9] = proto
	copy(packet[12:16], src[:])
	copy(packet[16:20], dst[:])
	return append(packet, payload...)
}

func tcpSegment(srcPort, dstPort uint16, flags byte) []byte {
	segment := make([]byte, 20)
	binary.BigEndian.PutUint16(segment[0:2], srcPort)
	binary.BigEndian.PutUint16(segment[2:4], dstPort)
	binary.BigEndian.PutUint32(segment[4:8], 100)
	binary.BigEndian.PutUint32(segment[8:12], 200)
	segment[12] = 5 << 4
	segment[13] = flags
	binary.BigEndian.PutUint16(segment[14:16], 65535)
	return segment
}

func udpDatagram(srcPort, dstPort uint16) []byte {
	datagram := make([]byte, 8)
	binary.BigEndian.PutUint16(datagram[0:2], srcPort)
	binary.BigEndian.PutUint16(datagram[2:4], dstPort)
	binary.BigEndian.PutUint16(datagram[4:6], 8)
	return datagram
}

func TestDecodePcapEthernetTCPAndUDP(t *testing.T) {
	builder := newPcapBuilder(1, binary.LittleEndian)
	builder.add(1700000000, 500000,
		ethernetFrame(0x0800, ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, tcpSegment(12345, 443, 0x02))))
	builder.add(1700000001, 250000,
		ethernetFrame(0x0800, ipv4Packet(17, [4]byte{10, 0, 0, 2}, [4]byte{8, 8, 8, 8}, udpDatagram(5353, 53))))
	path := builder.writeTo(t)

	packets, err := DecodePcap(path, 10)
	if err != nil {
		t.Fatalf("DecodePcap: %v", err)
	}
	if len(packets) != 2 {
		t.Fatalf("packets = %d, want 2", len(packets))
	}

	tcp := packets[0]
	if tcp.Protocol != "TCP" || tcp.Src != "10.0.0.1" || tcp.Dst != "10.0.0.2" {
		t.Errorf("tcp packet = %+v", tcp)
	}
	if tcp.SrcPort != 12345 || tcp.DstPort != 443 {
		t.Errorf("tcp ports = %d -> %d", tcp.SrcPort, tcp.DstPort)
	}
	if !strings.Contains(tcp.Info, "Flags [S]") || !strings.Contains(tcp.Info, "Seq=100") {
		t.Errorf("tcp info = %q", tcp.Info)
	}
	if tcp.Index != 1 || tcp.Length != 54 {
		t.Errorf("tcp index/len = %d/%d", tcp.Index, tcp.Length)
	}
	if tcp.Time.Unix() != 1700000000 {
		t.Errorf("tcp time = %v", tcp.Time)
	}

	udp := packets[1]
	if udp.Protocol != "UDP" || udp.SrcPort != 5353 || udp.DstPort != 53 || !strings.Contains(udp.Info, "Len=8") {
		t.Errorf("udp packet = %+v", udp)
	}

	count, err := CountPcap(path)
	if err != nil {
		t.Fatalf("CountPcap: %v", err)
	}
	if count != 2 {
		t.Errorf("count = %d, want 2", count)
	}
}

func TestDecodePcapBigEndianAndLimit(t *testing.T) {
	builder := newPcapBuilder(1, binary.BigEndian)
	builder.add(1700000000, 0,
		ethernetFrame(0x0800, ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, tcpSegment(1000, 80, 0x18))))
	builder.add(1700000001, 0,
		ethernetFrame(0x0800, ipv4Packet(6, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, tcpSegment(1001, 80, 0x10))))
	path := builder.writeTo(t)

	packets, err := DecodePcap(path, 1)
	if err != nil {
		t.Fatalf("DecodePcap: %v", err)
	}
	if len(packets) != 1 || packets[0].SrcPort != 1000 {
		t.Fatalf("limited packets = %+v", packets)
	}
	if !strings.Contains(packets[0].Info, "Flags [P.]") {
		t.Errorf("tcp flags info = %q", packets[0].Info)
	}
}

func TestDecodePcapLinuxCooked(t *testing.T) {
	builder := newPcapBuilder(113, binary.LittleEndian)
	sll := make([]byte, 16)
	binary.BigEndian.PutUint16(sll[14:16], 0x0800)
	frame := append(sll, ipv4Packet(6, [4]byte{192, 168, 0, 10}, [4]byte{1, 2, 3, 4}, tcpSegment(40000, 443, 0x10))...)
	builder.add(1700000000, 0, frame)
	path := builder.writeTo(t)

	packets, err := DecodePcap(path, 5)
	if err != nil {
		t.Fatalf("DecodePcap: %v", err)
	}
	if len(packets) != 1 || packets[0].Protocol != "TCP" {
		t.Fatalf("packets = %+v", packets)
	}
	if packets[0].Src != "192.168.0.10" || packets[0].Dst != "1.2.3.4" || packets[0].DstPort != 443 {
		t.Errorf("packet = %+v", packets[0])
	}
}

func TestDecodePcapVLAN(t *testing.T) {
	builder := newPcapBuilder(1, binary.LittleEndian)
	builder.add(1700000000, 0,
		vlanFrame(0x0800, ipv4Packet(17, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, udpDatagram(1000, 2000))))
	path := builder.writeTo(t)

	packets, err := DecodePcap(path, 5)
	if err != nil {
		t.Fatalf("DecodePcap: %v", err)
	}
	if len(packets) != 1 || packets[0].Protocol != "UDP" || packets[0].DstPort != 2000 {
		t.Fatalf("packets = %+v", packets)
	}
}

func TestDecodePcapTruncatedTrailingRecord(t *testing.T) {
	builder := newPcapBuilder(1, binary.LittleEndian)
	builder.add(1700000000, 0,
		ethernetFrame(0x0800, ipv4Packet(17, [4]byte{10, 0, 0, 1}, [4]byte{10, 0, 0, 2}, udpDatagram(1, 2))))
	// Append a partial record header.
	builder.buf.Write([]byte{0, 0, 0})
	path := builder.writeTo(t)

	count, err := CountPcap(path)
	if err != nil {
		t.Fatalf("CountPcap: %v", err)
	}
	if count != 1 {
		t.Errorf("count = %d, want 1", count)
	}
	packets, err := DecodePcap(path, 5)
	if err != nil {
		t.Fatalf("DecodePcap: %v", err)
	}
	if len(packets) != 1 {
		t.Errorf("packets = %d, want 1", len(packets))
	}
}

func TestDecodePcapRejectsPcapng(t *testing.T) {
	path := filepath.Join(t.TempDir(), "capture.pcapng")
	if err := os.WriteFile(path, []byte{0x0a, 0x0d, 0x0d, 0x0a, 0, 0, 0, 0}, 0600); err != nil {
		t.Fatalf("write: %v", err)
	}
	if _, err := CountPcap(path); err == nil || !strings.Contains(err.Error(), "pcapng") {
		t.Fatalf("error = %v, want pcapng rejection", err)
	}
}

func TestDecodePacketShortFrames(t *testing.T) {
	// None of these may panic.
	for _, data := range [][]byte{nil, {0x45}, make([]byte, 10), make([]byte, 14), make([]byte, 34)} {
		_ = decodePacket(1, data)
		_ = decodePacket(113, data)
		_ = decodePacket(276, data)
		_ = decodePacket(0, data)
		_ = decodePacket(101, data)
	}
}
