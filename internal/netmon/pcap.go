package netmon

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"strings"
	"time"
)

// Packet is one decoded pcap record, shaped for a Wireshark-style packet list.
type Packet struct {
	Index    int       `json:"index"`
	Time     time.Time `json:"time"`
	Length   int       `json:"length"`
	Captured int       `json:"captured"`
	Src      string    `json:"src,omitempty"`
	Dst      string    `json:"dst,omitempty"`
	SrcPort  int       `json:"src_port,omitempty"`
	DstPort  int       `json:"dst_port,omitempty"`
	Protocol string    `json:"protocol"`
	Info     string    `json:"info,omitempty"`
}

// pcapInfo is the parsed global header of a classic pcap file.
type pcapInfo struct {
	order    binary.ByteOrder
	nano     bool
	linkType uint32
}

const maxPcapRecordSize = 16 << 20 // 16 MiB, a generous sanity bound

var errTruncatedPcap = errors.New("truncated pcap")

// readPcapHeader parses a classic pcap global header (including the
// microsecond and nanosecond magic variants). pcapng is rejected explicitly.
func readPcapHeader(r io.Reader) (pcapInfo, error) {
	var magic [4]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return pcapInfo{}, fmt.Errorf("failed to read pcap header: %w", err)
	}

	var info pcapInfo
	switch {
	case magic[0] == 0xd4 && magic[1] == 0xc3 && magic[2] == 0xb2 && magic[3] == 0xa1:
		info.order = binary.LittleEndian
	case magic[0] == 0xa1 && magic[1] == 0xb2 && magic[2] == 0xc3 && magic[3] == 0xd4:
		info.order = binary.BigEndian
	case magic[0] == 0x4d && magic[1] == 0x3c && magic[2] == 0xb2 && magic[3] == 0xa1:
		info.order, info.nano = binary.LittleEndian, true
	case magic[0] == 0xa1 && magic[1] == 0xb2 && magic[2] == 0x3c && magic[3] == 0x4d:
		info.order, info.nano = binary.BigEndian, true
	case magic[0] == 0x0a && magic[1] == 0x0d && magic[2] == 0x0d && magic[3] == 0x0a:
		return pcapInfo{}, errors.New("pcapng files are not supported; capture in classic pcap format")
	default:
		return pcapInfo{}, fmt.Errorf("unrecognized pcap magic % x", magic[:])
	}

	// version (4), thiszone (4), sigfigs (4), snaplen (4), network (4).
	var rest [20]byte
	if _, err := io.ReadFull(r, rest[:]); err != nil {
		return pcapInfo{}, fmt.Errorf("failed to read pcap header: %w", err)
	}
	info.linkType = info.order.Uint32(rest[16:20])
	return info, nil
}

type pcapRecord struct {
	tsSec   uint32
	tsFrac  uint32
	inclLen uint32
	origLen uint32
}

// readPcapRecordHeader reads one 16-byte record header.
func readPcapRecordHeader(r io.Reader, order binary.ByteOrder) (pcapRecord, error) {
	var hdr [16]byte
	if _, err := io.ReadFull(r, hdr[:]); err != nil {
		if errors.Is(err, io.EOF) {
			return pcapRecord{}, io.EOF
		}
		if errors.Is(err, io.ErrUnexpectedEOF) {
			return pcapRecord{}, errTruncatedPcap
		}
		return pcapRecord{}, err
	}
	return pcapRecord{
		tsSec:   order.Uint32(hdr[0:4]),
		tsFrac:  order.Uint32(hdr[4:8]),
		inclLen: order.Uint32(hdr[8:12]),
		origLen: order.Uint32(hdr[12:16]),
	}, nil
}

func (rec pcapRecord) timestamp(nano bool) time.Time {
	if nano {
		return time.Unix(int64(rec.tsSec), int64(rec.tsFrac))
	}
	return time.Unix(int64(rec.tsSec), int64(rec.tsFrac)*1000)
}

// CountPcap returns the number of packet records in a pcap file. Data is
// skipped without decoding, so this is cheap relative to the file size.
func CountPcap(path string) (int64, error) {
	_, count, err := scanPcap(path, 0)
	return count, err
}

// DecodePcap returns up to limit decoded packet summaries. A limit <= 0
// returns no packets; callers should pass an explicit bound.
func DecodePcap(path string, limit int) ([]Packet, error) {
	packets, _, err := scanPcap(path, limit)
	return packets, err
}

// scanPcap walks the file once, counting every record and decoding at most
// limit of them. A capture killed mid-write may end in a partial record; that
// trailing record is ignored rather than failing the whole file.
func scanPcap(path string, limit int) ([]Packet, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer f.Close()

	info, err := readPcapHeader(f)
	if err != nil {
		return nil, 0, err
	}

	packets := make([]Packet, 0, minInt(limit, 64))
	var count int64

	for {
		if limit > 0 && len(packets) >= limit {
			// The packet list is complete; do not scan the rest of a large
			// capture just to re-count records the metadata already knows.
			break
		}
		rec, err := readPcapRecordHeader(f, info.order)
		if errors.Is(err, io.EOF) || errors.Is(err, errTruncatedPcap) {
			break
		}
		if err != nil {
			return packets, count, err
		}
		if rec.inclLen > maxPcapRecordSize {
			return packets, count, fmt.Errorf("pcap record %d is too large (%d bytes)", count+1, rec.inclLen)
		}
		count++

		if limit > 0 && len(packets) < limit {
			data := make([]byte, rec.inclLen)
			if _, err := io.ReadFull(f, data); err != nil {
				if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
					break
				}
				return packets, count, err
			}
			packet := decodePacket(info.linkType, data)
			packet.Index = int(count)
			packet.Time = rec.timestamp(info.nano)
			packet.Length = int(rec.origLen)
			packet.Captured = int(rec.inclLen)
			packets = append(packets, packet)
			continue
		}

		if _, err := io.CopyN(io.Discard, f, int64(rec.inclLen)); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return packets, count, err
		}
	}
	return packets, count, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// decodePacket decodes one link-layer frame into a packet summary.
func decodePacket(linkType uint32, data []byte) Packet {
	switch linkType {
	case 1: // DLT_EN10MB
		return decodeEthernet(data)
	case 113: // DLT_LINUX_SLL
		if len(data) < 16 {
			return Packet{Protocol: "SLL", Info: "truncated"}
		}
		proto := binary.BigEndian.Uint16(data[14:16])
		return decodeEtherType(proto, data[16:])
	case 276: // DLT_LINUX_SLL2
		if len(data) < 20 {
			return Packet{Protocol: "SLL2", Info: "truncated"}
		}
		proto := binary.BigEndian.Uint16(data[0:2])
		return decodeEtherType(proto, data[20:])
	case 0, 108: // DLT_NULL / DLT_LOOP
		return decodeNullLoopback(data)
	case 101, 12: // DLT_RAW
		return decodeRawIP(data)
	default:
		return Packet{Protocol: "OTHER", Info: fmt.Sprintf("link type %d", linkType)}
	}
}

func decodeEthernet(data []byte) Packet {
	if len(data) < 14 {
		return Packet{Protocol: "Ethernet", Info: "truncated"}
	}
	offset := 12
	for i := 0; i < 4; i++ {
		if offset+2 > len(data) {
			return Packet{Protocol: "Ethernet", Info: "truncated"}
		}
		etherType := binary.BigEndian.Uint16(data[offset : offset+2])
		if etherType == 0x8100 || etherType == 0x88a8 || etherType == 0x9100 {
			offset += 4
			continue
		}
		return decodeEtherType(etherType, data[offset+2:])
	}
	return Packet{Protocol: "Ethernet", Info: "too many VLAN tags"}
}

func decodeEtherType(etherType uint16, payload []byte) Packet {
	switch etherType {
	case 0x0800:
		return decodeIPv4(payload)
	case 0x86dd:
		return decodeIPv6(payload)
	case 0x0806:
		return decodeARP(payload)
	default:
		return Packet{Protocol: fmt.Sprintf("ETH-0x%04x", etherType)}
	}
}

func decodeNullLoopback(data []byte) Packet {
	if len(data) < 4 {
		return Packet{Protocol: "LOOP", Info: "truncated"}
	}
	// The family is written in host byte order; accept either endianness.
	familyLE := binary.LittleEndian.Uint32(data[:4])
	familyBE := binary.BigEndian.Uint32(data[:4])
	switch {
	case familyLE == 2 || familyBE == 2:
		return decodeIPv4(data[4:])
	case familyLE == 10 || familyBE == 10 || familyLE == 24 || familyBE == 24 ||
		familyLE == 28 || familyBE == 28 || familyLE == 30 || familyBE == 30:
		return decodeIPv6(data[4:])
	default:
		return Packet{Protocol: "LOOP", Info: fmt.Sprintf("family %d", familyLE)}
	}
}

func decodeRawIP(data []byte) Packet {
	if len(data) == 0 {
		return Packet{Protocol: "RAW", Info: "truncated"}
	}
	switch data[0] >> 4 {
	case 4:
		return decodeIPv4(data)
	case 6:
		return decodeIPv6(data)
	default:
		return Packet{Protocol: "RAW"}
	}
}

func decodeIPv4(data []byte) Packet {
	if len(data) < 20 {
		return Packet{Protocol: "IPv4", Info: "truncated"}
	}
	ihl := int(data[0]&0x0f) * 4
	if data[0]>>4 != 4 || ihl < 20 || len(data) < ihl {
		return Packet{Protocol: "IPv4", Info: "bad header"}
	}

	frag := binary.BigEndian.Uint16(data[6:8])
	packet := Packet{
		Protocol: "IPv4",
		Src:      net.IP(data[12:16]).String(),
		Dst:      net.IP(data[16:20]).String(),
	}
	if frag&0x1fff != 0 {
		packet.Info = "fragment"
		return packet
	}

	switch data[9] {
	case 1:
		return decodeICMP(packet, data[ihl:])
	case 6:
		return decodeTCP(packet, data[ihl:])
	case 17:
		return decodeUDP(packet, data[ihl:])
	default:
		packet.Info = fmt.Sprintf("ip-proto-%d", data[9])
		return packet
	}
}

func decodeIPv6(data []byte) Packet {
	if len(data) < 40 {
		return Packet{Protocol: "IPv6", Info: "truncated"}
	}
	packet := Packet{
		Protocol: "IPv6",
		Src:      net.IP(data[8:24]).String(),
		Dst:      net.IP(data[24:40]).String(),
	}
	next := data[6]
	payload := data[40:]

	// Skip common extension headers. Each iteration consumes one header with
	// a bounded loop so malformed input cannot run away.
	for i := 0; i < 8; i++ {
		switch next {
		case 0, 43, 60: // hop-by-hop, routing, destination options
			if len(payload) < 8 {
				packet.Info = "truncated extension header"
				return packet
			}
			next = payload[0]
			length := (int(payload[1]) + 1) * 8
			if length > len(payload) {
				packet.Info = "truncated extension header"
				return packet
			}
			payload = payload[length:]
		case 44: // fragment
			if len(payload) < 8 {
				packet.Info = "truncated fragment header"
				return packet
			}
			next = payload[0]
			payload = payload[8:]
		case 51: // authentication header
			if len(payload) < 8 {
				packet.Info = "truncated authentication header"
				return packet
			}
			next = payload[0]
			length := (int(payload[1]) + 2) * 4
			if length > len(payload) {
				packet.Info = "truncated authentication header"
				return packet
			}
			payload = payload[length:]
		default:
			goto transport
		}
	}

transport:
	switch next {
	case 6:
		return decodeTCP(packet, payload)
	case 17:
		return decodeUDP(packet, payload)
	case 58:
		return decodeICMPv6(packet, payload)
	default:
		packet.Info = fmt.Sprintf("next-header-%d", next)
		return packet
	}
}

func decodeTCP(packet Packet, data []byte) Packet {
	packet.Protocol = "TCP"
	if len(data) < 20 {
		packet.Info = "truncated TCP"
		return packet
	}
	packet.SrcPort = int(binary.BigEndian.Uint16(data[0:2]))
	packet.DstPort = int(binary.BigEndian.Uint16(data[2:4]))
	seq := binary.BigEndian.Uint32(data[4:8])
	ack := binary.BigEndian.Uint32(data[8:12])
	flags := data[13]
	window := binary.BigEndian.Uint16(data[14:16])
	headerLen := int(data[12]>>4) * 4
	if headerLen < 20 || headerLen > len(data) {
		headerLen = 20
	}

	info := "Flags [" + tcpFlags(flags) + "]"
	if flags&0x02 != 0 { // SYN
		info += fmt.Sprintf(" Seq=%d", seq)
	}
	if flags&0x10 != 0 { // ACK
		info += fmt.Sprintf(" Ack=%d", ack)
	}
	info += fmt.Sprintf(" Win=%d Len=%d", window, len(data)-headerLen)
	packet.Info = info
	return packet
}

func tcpFlags(flags byte) string {
	var b strings.Builder
	appendFlag := func(mask byte, ch byte) {
		if flags&mask != 0 {
			b.WriteByte(ch)
		}
	}
	appendFlag(0x01, 'F')
	appendFlag(0x02, 'S')
	appendFlag(0x04, 'R')
	appendFlag(0x08, 'P')
	appendFlag(0x10, '.')
	appendFlag(0x20, 'U')
	appendFlag(0x40, 'E')
	appendFlag(0x80, 'C')
	return b.String()
}

func decodeUDP(packet Packet, data []byte) Packet {
	packet.Protocol = "UDP"
	if len(data) < 8 {
		packet.Info = "truncated UDP"
		return packet
	}
	packet.SrcPort = int(binary.BigEndian.Uint16(data[0:2]))
	packet.DstPort = int(binary.BigEndian.Uint16(data[2:4]))
	packet.Info = fmt.Sprintf("Len=%d", binary.BigEndian.Uint16(data[4:6]))
	return packet
}

func decodeICMP(packet Packet, data []byte) Packet {
	packet.Protocol = "ICMP"
	if len(data) < 4 {
		packet.Info = "truncated ICMP"
		return packet
	}
	packet.Info = fmt.Sprintf("Type=%d Code=%d", data[0], data[1])
	return packet
}

func decodeICMPv6(packet Packet, data []byte) Packet {
	packet.Protocol = "ICMPv6"
	if len(data) < 4 {
		packet.Info = "truncated ICMPv6"
		return packet
	}
	packet.Info = fmt.Sprintf("Type=%d Code=%d", data[0], data[1])
	return packet
}

func decodeARP(data []byte) Packet {
	packet := Packet{Protocol: "ARP"}
	if len(data) < 28 {
		packet.Info = "truncated ARP"
		return packet
	}
	op := binary.BigEndian.Uint16(data[6:8])
	senderIP := net.IP(data[14:18]).String()
	targetIP := net.IP(data[24:28]).String()
	packet.Src, packet.Dst = senderIP, targetIP
	switch op {
	case 1:
		packet.Info = fmt.Sprintf("who-has %s", targetIP)
	case 2:
		packet.Info = fmt.Sprintf("%s is-at", senderIP)
	default:
		packet.Info = fmt.Sprintf("op=%d", op)
	}
	return packet
}
