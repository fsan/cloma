package netmon

import (
	"encoding/binary"
	"encoding/hex"
	"fmt"
	"net"
	"strconv"
	"strings"
	"time"
)

// maxDetailHexBytes bounds the hex dump returned for one packet. The full
// frame is still available through the pcap download.
const maxDetailHexBytes = 65536

type fieldKind int

const (
	fieldString fieldKind = iota
	fieldNumber
	fieldIP
	fieldBytes
)

// fieldValue is one typed value for display-filter evaluation. A field can
// have several values (for example ip.addr covers both source and
// destination).
type fieldValue struct {
	kind fieldKind
	str  string
	num  int64
	ip   net.IP
	data []byte
}

// PacketField is one field in the protocol detail tree.
type PacketField struct {
	Field  string `json:"field"`
	Name   string `json:"name"`
	Value  string `json:"value"`
	Offset int    `json:"offset"`
	Length int    `json:"length"`
}

// PacketLayer is one protocol layer in the detail tree.
type PacketLayer struct {
	Name   string        `json:"name"`
	Short  string        `json:"short"`
	Fields []PacketField `json:"fields"`
}

// PacketDetail is a fully decoded packet for the inspector.
type PacketDetail struct {
	Packet    Packet        `json:"packet"`
	Layers    []PacketLayer `json:"layers"`
	Hex       string        `json:"hex"`
	Truncated bool          `json:"truncated"`

	// Fields is the typed field map used by display filters. It is not part
	// of the API payload.
	Fields map[string][]fieldValue `json:"-"`
}

type packetDecoder struct {
	data      []byte
	packet    Packet
	fields    map[string][]fieldValue
	layers    []PacketLayer
	protocols []string
}

// decodePacketDetail decodes one captured frame into a summary, a protocol
// tree and a typed field map.
func decodePacketDetail(linkType uint32, data []byte, index int, ts time.Time, origLen int) PacketDetail {
	return decodePacketInternal(linkType, data, index, ts, origLen, true)
}

// decodePacketSummary decodes a frame for a packet list without building the
// hex dump.
func decodePacketSummary(linkType uint32, data []byte, index int, ts time.Time, origLen int) Packet {
	return decodePacketInternal(linkType, data, index, ts, origLen, false).Packet
}

func decodePacketInternal(linkType uint32, data []byte, index int, ts time.Time, origLen int, wantHex bool) PacketDetail {
	if origLen <= 0 {
		origLen = len(data)
	}
	d := &packetDecoder{
		data:   data,
		fields: make(map[string][]fieldValue),
		packet: Packet{Index: index, Time: ts, Length: origLen, Captured: len(data)},
	}

	frame := d.addLayer("Frame", "frame")
	d.addNumber(frame, "frame.number", "Number", int64(index), 0, 0)
	d.addNumber(frame, "frame.len", "Length", int64(origLen), 0, 0)
	d.addNumber(frame, "frame.cap_len", "Captured length", int64(len(data)), 0, 0)
	if !ts.IsZero() {
		d.addString(frame, "frame.time", "Arrival time", ts.Format(time.RFC3339Nano), 0, 0)
	}

	d.decodeLink(linkType)
	d.addString(frame, "frame.protocols", "Protocols", strings.Join(d.protocols, ":"), 0, 0)

	var hexDump string
	truncated := false
	if wantHex {
		limit := len(data)
		if limit > maxDetailHexBytes {
			limit = maxDetailHexBytes
			truncated = true
		}
		hexDump = hex.EncodeToString(data[:limit])
	}
	return PacketDetail{
		Packet:    d.packet,
		Layers:    d.layers,
		Hex:       hexDump,
		Truncated: truncated,
		Fields:    d.fields,
	}
}

// ---- decoder helpers ---------------------------------------------------

func (d *packetDecoder) addLayer(name, short string) int {
	d.layers = append(d.layers, PacketLayer{Name: name, Short: short})
	return len(d.layers) - 1
}

func (d *packetDecoder) addField(layer int, field, name, display string, value fieldValue, offset, length int) {
	if layer >= 0 && layer < len(d.layers) {
		d.layers[layer].Fields = append(d.layers[layer].Fields, PacketField{
			Field: field, Name: name, Value: display, Offset: offset, Length: length,
		})
	}
	if field != "" {
		d.fields[field] = append(d.fields[field], value)
	}
}

// alias adds a typed value without adding a row to the detail tree.
func (d *packetDecoder) alias(field string, value fieldValue) {
	d.fields[field] = append(d.fields[field], value)
}

func (d *packetDecoder) addString(layer int, field, name, value string, offset, length int) {
	d.addField(layer, field, name, value, fieldValue{kind: fieldString, str: value}, offset, length)
}

func (d *packetDecoder) addNumber(layer int, field, name string, n int64, offset, length int) {
	d.addNumberDisplay(layer, field, name, n, strconv.FormatInt(n, 10), offset, length)
}

func (d *packetDecoder) addNumberDisplay(layer int, field, name string, n int64, display string, offset, length int) {
	d.addField(layer, field, name, display, fieldValue{kind: fieldNumber, num: n}, offset, length)
}

func (d *packetDecoder) addIP(layer int, field, name string, ip net.IP, offset, length int) {
	copied := append(net.IP(nil), ip...)
	d.addField(layer, field, name, copied.String(), fieldValue{kind: fieldIP, ip: copied}, offset, length)
}

func (d *packetDecoder) addBytes(layer int, field, name string, b []byte, offset, length int) {
	copied := append([]byte(nil), b...)
	d.addField(layer, field, name, bytePreview(copied), fieldValue{kind: fieldBytes, data: copied}, offset, length)
}

func (d *packetDecoder) addFlag(layer int, field, name string, on bool, offset int) {
	n := int64(0)
	display := "Not set"
	if on {
		n, display = 1, "Set"
	}
	d.addNumberDisplay(layer, field, name, n, display, offset, 0)
}

func (d *packetDecoder) present(short string) {
	d.alias(short, fieldValue{kind: fieldNumber, num: 1})
}

func (d *packetDecoder) protocol(short string) {
	for _, existing := range d.protocols {
		if existing == short {
			return
		}
	}
	d.protocols = append(d.protocols, short)
}

func bytePreview(b []byte) string {
	if len(b) == 0 {
		return "<0 bytes>"
	}
	printable := 0
	for _, c := range b {
		if c >= 0x20 && c < 0x7f || c == '\r' || c == '\n' || c == '\t' {
			printable++
		}
	}
	if printable*100/len(b) >= 70 {
		limit := len(b)
		if limit > 240 {
			limit = 240
		}
		text := string(b[:limit])
		text = strings.ReplaceAll(text, "\r", "")
		text = strings.ReplaceAll(text, "\n", " ")
		if limit < len(b) {
			return strconv.Quote(text) + "…"
		}
		return strconv.Quote(text)
	}
	return fmt.Sprintf("<%d bytes>", len(b))
}

func macString(b []byte) string {
	if len(b) < 6 {
		return hex.EncodeToString(b)
	}
	return net.HardwareAddr(b[:6]).String()
}

// ---- link layer --------------------------------------------------------

func (d *packetDecoder) decodeLink(linkType uint32) {
	switch linkType {
	case 1:
		d.decodeEthernetDetail()
	case 113:
		d.decodeSLLDetail(false)
	case 276:
		d.decodeSLLDetail(true)
	case 0, 108:
		d.decodeNullDetail()
	case 101, 12:
		d.decodeRawIPDetail()
	default:
		layer := d.addLayer("Data", "data")
		d.addNumber(layer, "data.len", "Length", int64(len(d.data)), 0, 0)
		d.addBytes(layer, "data.data", "Data", d.data, 0, len(d.data))
		d.protocol("data")
		d.packet.Protocol = "OTHER"
		d.packet.Info = fmt.Sprintf("link type %d", linkType)
	}
}

func (d *packetDecoder) decodeEthernetDetail() {
	layer := d.addLayer("Ethernet II", "eth")
	if len(d.data) < 14 {
		d.packet.Protocol = "Ethernet"
		d.packet.Info = "truncated"
		return
	}
	d.addString(layer, "eth.dst", "Destination", macString(d.data[0:6]), 0, 6)
	d.addString(layer, "eth.src", "Source", macString(d.data[6:12]), 6, 6)
	etherType := binary.BigEndian.Uint16(d.data[12:14])
	d.addNumberDisplay(layer, "eth.type", "Type", int64(etherType), fmt.Sprintf("0x%04x", etherType), 12, 2)
	d.protocol("eth")
	offset := 14

	for i := 0; i < 4; i++ {
		if etherType != 0x8100 && etherType != 0x88a8 && etherType != 0x9100 {
			break
		}
		if len(d.data) < offset+4 {
			d.packet.Protocol = "Ethernet"
			d.packet.Info = "truncated VLAN tag"
			return
		}
		vlan := d.addLayer("802.1Q Virtual LAN", "vlan")
		tci := binary.BigEndian.Uint16(d.data[offset : offset+2])
		d.addNumber(vlan, "vlan.priority", "Priority", int64(tci>>13), offset, 1)
		d.addFlag(vlan, "vlan.dei", "DEI", tci&0x1000 != 0, offset)
		d.addNumber(vlan, "vlan.id", "VLAN ID", int64(tci&0x0fff), offset, 2)
		etherType = binary.BigEndian.Uint16(d.data[offset+2 : offset+4])
		d.addNumberDisplay(vlan, "vlan.etype", "Type", int64(etherType), fmt.Sprintf("0x%04x", etherType), offset+2, 2)
		d.protocol("vlan")
		offset += 4
	}

	d.decodeEtherTypeDetail(etherType, offset)
}

func (d *packetDecoder) decodeEtherTypeDetail(etherType uint16, offset int) {
	switch etherType {
	case 0x0800:
		d.decodeIPv4Detail(offset)
	case 0x86dd:
		d.decodeIPv6Detail(offset)
	case 0x0806:
		d.decodeARPDetail(offset)
	default:
		d.packet.Protocol = fmt.Sprintf("ETH-0x%04x", etherType)
		if offset < len(d.data) {
			d.addData(d.data[offset:], offset)
		}
	}
}

func (d *packetDecoder) decodeSLLDetail(v2 bool) {
	name, short := "Linux cooked capture", "sll"
	if v2 {
		name, short = "Linux cooked capture v2", "sll2"
	}
	layer := d.addLayer(name, short)
	d.protocol(short)
	if v2 {
		if len(d.data) < 20 {
			d.packet.Protocol = "SLL"
			d.packet.Info = "truncated"
			return
		}
		proto := binary.BigEndian.Uint16(d.data[0:2])
		d.addNumberDisplay(layer, "sll2.protocol", "Protocol", int64(proto), fmt.Sprintf("0x%04x", proto), 0, 2)
		d.addNumber(layer, "sll2.reserved", "Reserved", int64(binary.BigEndian.Uint16(d.data[2:4])), 2, 2)
		d.addNumber(layer, "sll2.ifindex", "Interface index", int64(binary.BigEndian.Uint32(d.data[4:8])), 4, 4)
		d.addNumber(layer, "sll2.hatype", "Link-layer address type", int64(binary.BigEndian.Uint16(d.data[8:10])), 8, 2)
		d.addNumber(layer, "sll2.pkttype", "Packet type", int64(d.data[10]), 10, 1)
		d.addNumber(layer, "sll2.halen", "Link-layer address length", int64(d.data[11]), 11, 1)
		d.addString(layer, "sll2.src", "Source", macString(d.data[12:20]), 12, 8)
		d.decodeEtherTypeDetail(proto, 20)
		return
	}
	if len(d.data) < 16 {
		d.packet.Protocol = "SLL"
		d.packet.Info = "truncated"
		return
	}
	proto := binary.BigEndian.Uint16(d.data[14:16])
	d.addNumber(layer, "sll.pkttype", "Packet type", int64(binary.BigEndian.Uint16(d.data[0:2])), 0, 2)
	d.addNumber(layer, "sll.hatype", "Link-layer address type", int64(binary.BigEndian.Uint16(d.data[2:4])), 2, 2)
	d.addNumber(layer, "sll.halen", "Link-layer address length", int64(binary.BigEndian.Uint16(d.data[4:6])), 4, 2)
	d.addString(layer, "sll.src", "Source", macString(d.data[6:14]), 6, 8)
	d.addNumberDisplay(layer, "sll.etype", "Protocol", int64(proto), fmt.Sprintf("0x%04x", proto), 14, 2)
	d.decodeEtherTypeDetail(proto, 16)
}

func (d *packetDecoder) decodeNullDetail() {
	layer := d.addLayer("Null/Loopback", "null")
	if len(d.data) < 4 {
		d.packet.Protocol = "LOOP"
		d.packet.Info = "truncated"
		return
	}
	familyLE := binary.LittleEndian.Uint32(d.data[0:4])
	familyBE := binary.BigEndian.Uint32(d.data[0:4])
	family := familyLE
	if familyBE < familyLE || familyLE > 100 {
		family = familyBE
	}
	d.addNumber(layer, "null.family", "Family", int64(family), 0, 4)
	d.protocol("null")
	switch {
	case family == 2:
		d.decodeIPv4Detail(4)
	case family == 10 || family == 24 || family == 28 || family == 30:
		d.decodeIPv6Detail(4)
	default:
		d.packet.Protocol = "LOOP"
		d.packet.Info = fmt.Sprintf("family %d", family)
	}
}

func (d *packetDecoder) decodeRawIPDetail() {
	if len(d.data) == 0 {
		d.packet.Protocol = "RAW"
		d.packet.Info = "truncated"
		return
	}
	switch d.data[0] >> 4 {
	case 4:
		d.decodeIPv4Detail(0)
	case 6:
		d.decodeIPv6Detail(0)
	default:
		d.packet.Protocol = "RAW"
	}
}

// ---- network layer -----------------------------------------------------

func (d *packetDecoder) decodeIPv4Detail(offset int) {
	layer := d.addLayer("Internet Protocol Version 4", "ip")
	d.present("ip")
	d.protocol("ip")
	if len(d.data) < offset+20 {
		d.packet.Protocol = "IPv4"
		d.packet.Info = "truncated"
		return
	}
	hdr := d.data[offset:]
	ihl := int(hdr[0]&0x0f) * 4
	d.addNumber(layer, "ip.version", "Version", int64(hdr[0]>>4), offset, 1)
	d.addNumber(layer, "ip.hdr_len", "Header Length", int64(ihl), offset, 1)
	d.addNumber(layer, "ip.dsfield", "Differentiated Services Field", int64(hdr[1]), offset+1, 1)
	totalLen := int(binary.BigEndian.Uint16(hdr[2:4]))
	d.addNumber(layer, "ip.len", "Total Length", int64(totalLen), offset+2, 2)
	d.addNumber(layer, "ip.id", "Identification", int64(binary.BigEndian.Uint16(hdr[4:6])), offset+4, 2)
	flags := binary.BigEndian.Uint16(hdr[6:8])
	d.addNumberDisplay(layer, "ip.flags", "Flags", int64(flags>>13), fmt.Sprintf("0x%02x", flags>>13), offset+6, 1)
	d.addFlag(layer, "ip.flags.df", "Don't fragment", flags&0x4000 != 0, offset+6)
	d.addFlag(layer, "ip.flags.mf", "More fragments", flags&0x2000 != 0, offset+6)
	d.addNumber(layer, "ip.frag_offset", "Fragment offset", int64(flags&0x1fff), offset+6, 2)
	d.addNumber(layer, "ip.ttl", "Time to Live", int64(hdr[8]), offset+8, 1)
	d.addNumber(layer, "ip.proto", "Protocol", int64(hdr[9]), offset+9, 1)
	d.addNumberDisplay(layer, "ip.checksum", "Header checksum", int64(binary.BigEndian.Uint16(hdr[10:12])),
		fmt.Sprintf("0x%04x", binary.BigEndian.Uint16(hdr[10:12])), offset+10, 2)
	src := net.IP(hdr[12:16])
	dst := net.IP(hdr[16:20])
	d.addIP(layer, "ip.src", "Source Address", src, offset+12, 4)
	d.addIP(layer, "ip.dst", "Destination Address", dst, offset+16, 4)
	d.alias("ip.addr", fieldValue{kind: fieldIP, ip: append(net.IP(nil), src...)})
	d.alias("ip.addr", fieldValue{kind: fieldIP, ip: append(net.IP(nil), dst...)})
	d.packet.Src = src.String()
	d.packet.Dst = dst.String()
	d.packet.Protocol = "IPv4"
	d.packet.Info = ""

	if ihl < 20 || len(hdr) < ihl {
		d.packet.Info = "bad or truncated header"
		return
	}
	if flags&0x1fff != 0 {
		d.packet.Info = "fragment"
		return
	}
	if totalLen >= ihl && totalLen < len(hdr) {
		hdr = hdr[:totalLen]
	}
	payload := hdr[ihl:]
	d.decodeIPProtocol(hdr[9], payload, offset+ihl)
}

func (d *packetDecoder) decodeIPv6Detail(offset int) {
	layer := d.addLayer("Internet Protocol Version 6", "ipv6")
	d.present("ipv6")
	d.protocol("ipv6")
	if len(d.data) < offset+40 {
		d.packet.Protocol = "IPv6"
		d.packet.Info = "truncated"
		return
	}
	hdr := d.data[offset:]
	version := int64(hdr[0] >> 4)
	tclass := int64((uint16(hdr[0]&0x0f) << 4) | uint16(hdr[1]>>4))
	flow := int64(uint32(hdr[1]&0x0f)<<16 | uint32(hdr[2])<<8 | uint32(hdr[3]))
	d.addNumber(layer, "ipv6.version", "Version", version, offset, 1)
	d.addNumber(layer, "ipv6.tclass", "Traffic Class", tclass, offset, 2)
	d.addNumber(layer, "ipv6.flow", "Flow Label", flow, offset+1, 3)
	payloadLen := int(binary.BigEndian.Uint16(hdr[4:6]))
	d.addNumber(layer, "ipv6.plen", "Payload Length", int64(payloadLen), offset+4, 2)
	next := hdr[6]
	d.addNumber(layer, "ipv6.nxt", "Next Header", int64(next), offset+6, 1)
	d.addNumber(layer, "ipv6.hlim", "Hop Limit", int64(hdr[7]), offset+7, 1)
	src := net.IP(hdr[8:24])
	dst := net.IP(hdr[24:40])
	d.addIP(layer, "ipv6.src", "Source Address", src, offset+8, 16)
	d.addIP(layer, "ipv6.dst", "Destination Address", dst, offset+24, 16)
	d.alias("ipv6.addr", fieldValue{kind: fieldIP, ip: append(net.IP(nil), src...)})
	d.alias("ipv6.addr", fieldValue{kind: fieldIP, ip: append(net.IP(nil), dst...)})
	d.packet.Src = src.String()
	d.packet.Dst = dst.String()
	d.packet.Protocol = "IPv6"
	d.packet.Info = ""

	pos := offset + 40
	end := len(d.data)
	if payloadLen > 0 && pos+payloadLen < end {
		end = pos + payloadLen
	}

	for i := 0; i < 8; i++ {
		switch next {
		case 0, 43, 60, 51, 44:
			if pos+8 > end {
				d.packet.Info = "truncated extension header"
				return
			}
			ext := d.addLayer("IPv6 Extension Header", "ipv6.ext")
			d.addNumber(ext, "ipv6.ext.next", "Next Header", int64(hdrOf(d.data, pos, 0)), pos, 1)
			length := 0
			switch next {
			case 51:
				length = (int(hdrOf(d.data, pos, 1)) + 2) * 4
			case 44:
				length = 8
			default:
				length = (int(hdrOf(d.data, pos, 1)) + 1) * 8
			}
			d.addNumber(ext, "ipv6.ext.len", "Header Length", int64(length), pos, 2)
			d.addString(ext, "ipv6.ext.type", "Extension", ipv6ExtensionName(next), pos, 1)
			d.protocol("ipv6.ext")
			if length <= 0 || pos+length > end {
				d.packet.Info = "bad extension header length"
				return
			}
			next = hdrOf(d.data, pos, 0)
			pos += length
		default:
			d.decodeIPProtocol(next, d.data[pos:end], pos)
			return
		}
	}
	d.packet.Info = "too many extension headers"
}

func hdrOf(data []byte, pos, rel int) byte {
	if pos+rel >= 0 && pos+rel < len(data) {
		return data[pos+rel]
	}
	return 0
}

func ipv6ExtensionName(next byte) string {
	switch next {
	case 0:
		return "Hop-by-Hop Options"
	case 43:
		return "Routing"
	case 44:
		return "Fragment"
	case 51:
		return "Authentication"
	case 60:
		return "Destination Options"
	default:
		return fmt.Sprintf("Extension %d", next)
	}
}

func (d *packetDecoder) decodeIPProtocol(proto byte, payload []byte, offset int) {
	switch proto {
	case 6:
		d.decodeTCPDetail(payload, offset)
	case 17:
		d.decodeUDPDetail(payload, offset)
	case 1:
		d.decodeICMPDetail(payload, offset)
	case 58:
		d.decodeICMPv6Detail(payload, offset)
	default:
		d.packet.Info = fmt.Sprintf("ip-proto-%d", proto)
		if len(payload) > 0 {
			d.addData(payload, offset)
		}
	}
}

// ---- transport layer ---------------------------------------------------

func (d *packetDecoder) decodeTCPDetail(data []byte, offset int) {
	layer := d.addLayer("Transmission Control Protocol", "tcp")
	d.present("tcp")
	d.protocol("tcp")
	d.packet.Protocol = "TCP"
	if len(data) < 20 {
		d.packet.Info = "truncated TCP"
		return
	}
	sport := int(binary.BigEndian.Uint16(data[0:2]))
	dport := int(binary.BigEndian.Uint16(data[2:4]))
	seq := binary.BigEndian.Uint32(data[4:8])
	ack := binary.BigEndian.Uint32(data[8:12])
	dataOffset := int(data[12]>>4) * 4
	flags := data[13]
	window := binary.BigEndian.Uint16(data[14:16])

	d.addNumber(layer, "tcp.srcport", "Source Port", int64(sport), offset, 2)
	d.addNumber(layer, "tcp.dstport", "Destination Port", int64(dport), offset+2, 2)
	d.alias("tcp.port", fieldValue{kind: fieldNumber, num: int64(sport)})
	d.alias("tcp.port", fieldValue{kind: fieldNumber, num: int64(dport)})
	d.addNumber(layer, "tcp.seq", "Sequence Number", int64(seq), offset+4, 4)
	d.addNumber(layer, "tcp.ack", "Acknowledgment Number", int64(ack), offset+8, 4)
	d.addNumber(layer, "tcp.hdr_len", "Header Length", int64(dataOffset), offset+12, 1)
	d.addNumberDisplay(layer, "tcp.flags", "Flags", int64(flags), fmt.Sprintf("0x%02x", flags), offset+13, 1)
	d.addString(layer, "tcp.flags.str", "Flags string", tcpFlags(flags), offset+13, 1)
	d.addFlag(layer, "tcp.flags.cwr", "CWR", flags&0x80 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.ece", "ECE", flags&0x40 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.urg", "URG", flags&0x20 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.ack", "ACK", flags&0x10 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.psh", "PSH", flags&0x08 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.rst", "RST", flags&0x04 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.syn", "SYN", flags&0x02 != 0, offset+13)
	d.addFlag(layer, "tcp.flags.fin", "FIN", flags&0x01 != 0, offset+13)
	d.addNumber(layer, "tcp.window_size", "Window", int64(window), offset+14, 2)
	checksum := binary.BigEndian.Uint16(data[16:18])
	d.addNumberDisplay(layer, "tcp.checksum", "Checksum", int64(checksum), fmt.Sprintf("0x%04x", checksum), offset+16, 2)
	d.addNumber(layer, "tcp.urgent_pointer", "Urgent Pointer", int64(binary.BigEndian.Uint16(data[18:20])), offset+18, 2)

	if dataOffset < 20 || dataOffset > len(data) {
		dataOffset = 20
	}
	payload := data[dataOffset:]
	d.addNumber(layer, "tcp.len", "TCP Segment Length", int64(len(payload)), offset+dataOffset, 0)
	if len(payload) > 0 {
		d.alias("tcp.payload", fieldValue{kind: fieldBytes, data: append([]byte(nil), payload...)})
	}

	d.packet.SrcPort = sport
	d.packet.DstPort = dport
	info := "Flags [" + tcpFlags(flags) + "]"
	if flags&0x02 != 0 {
		info += fmt.Sprintf(" Seq=%d", seq)
	}
	if flags&0x10 != 0 {
		info += fmt.Sprintf(" Ack=%d", ack)
	}
	info += fmt.Sprintf(" Win=%d Len=%d", window, len(payload))
	d.packet.Info = info

	if len(payload) > 0 {
		if d.decodeApplication("tcp", payload, offset+dataOffset, sport, dport) {
			return
		}
		d.addData(payload, offset+dataOffset)
	}
}

func (d *packetDecoder) decodeUDPDetail(data []byte, offset int) {
	layer := d.addLayer("User Datagram Protocol", "udp")
	d.present("udp")
	d.protocol("udp")
	d.packet.Protocol = "UDP"
	if len(data) < 8 {
		d.packet.Info = "truncated UDP"
		return
	}
	sport := int(binary.BigEndian.Uint16(data[0:2]))
	dport := int(binary.BigEndian.Uint16(data[2:4]))
	length := int(binary.BigEndian.Uint16(data[4:6]))
	checksum := binary.BigEndian.Uint16(data[6:8])

	d.addNumber(layer, "udp.srcport", "Source Port", int64(sport), offset, 2)
	d.addNumber(layer, "udp.dstport", "Destination Port", int64(dport), offset+2, 2)
	d.alias("udp.port", fieldValue{kind: fieldNumber, num: int64(sport)})
	d.alias("udp.port", fieldValue{kind: fieldNumber, num: int64(dport)})
	d.addNumber(layer, "udp.length", "Length", int64(length), offset+4, 2)
	d.addNumberDisplay(layer, "udp.checksum", "Checksum", int64(checksum), fmt.Sprintf("0x%04x", checksum), offset+6, 2)

	payload := data[8:]
	if length >= 8 && length-8 < len(payload) {
		payload = payload[:length-8]
	}
	d.packet.SrcPort = sport
	d.packet.DstPort = dport
	d.packet.Info = fmt.Sprintf("Len=%d", length)
	if len(payload) > 0 {
		d.alias("udp.payload", fieldValue{kind: fieldBytes, data: append([]byte(nil), payload...)})
		if d.decodeApplication("udp", payload, offset+8, sport, dport) {
			return
		}
		d.addData(payload, offset+8)
	}
}

func (d *packetDecoder) decodeICMPDetail(data []byte, offset int) {
	layer := d.addLayer("Internet Control Message Protocol", "icmp")
	d.present("icmp")
	d.protocol("icmp")
	d.packet.Protocol = "ICMP"
	if len(data) < 4 {
		d.packet.Info = "truncated ICMP"
		return
	}
	d.addNumber(layer, "icmp.type", "Type", int64(data[0]), offset, 1)
	d.addNumber(layer, "icmp.code", "Code", int64(data[1]), offset+1, 1)
	if len(data) >= 4 {
		checksum := binary.BigEndian.Uint16(data[2:4])
		d.addNumberDisplay(layer, "icmp.checksum", "Checksum", int64(checksum), fmt.Sprintf("0x%04x", checksum), offset+2, 2)
	}
	d.packet.Info = fmt.Sprintf("Type=%d Code=%d", data[0], data[1])
	if len(data) > 8 {
		d.addData(data[8:], offset+8)
	}
}

func (d *packetDecoder) decodeICMPv6Detail(data []byte, offset int) {
	layer := d.addLayer("Internet Control Message Protocol v6", "icmpv6")
	d.present("icmpv6")
	d.protocol("icmpv6")
	d.packet.Protocol = "ICMPv6"
	if len(data) < 4 {
		d.packet.Info = "truncated ICMPv6"
		return
	}
	d.addNumber(layer, "icmpv6.type", "Type", int64(data[0]), offset, 1)
	d.addNumber(layer, "icmpv6.code", "Code", int64(data[1]), offset+1, 1)
	checksum := binary.BigEndian.Uint16(data[2:4])
	d.addNumberDisplay(layer, "icmpv6.checksum", "Checksum", int64(checksum), fmt.Sprintf("0x%04x", checksum), offset+2, 2)
	d.packet.Info = fmt.Sprintf("Type=%d Code=%d", data[0], data[1])
	if len(data) > 8 {
		d.addData(data[8:], offset+8)
	}
}

func (d *packetDecoder) decodeARPDetail(offset int) {
	layer := d.addLayer("Address Resolution Protocol", "arp")
	d.present("arp")
	d.protocol("arp")
	d.packet.Protocol = "ARP"
	if len(d.data) < offset+28 {
		d.packet.Info = "truncated ARP"
		return
	}
	data := d.data[offset:]
	hwType := binary.BigEndian.Uint16(data[0:2])
	protoType := binary.BigEndian.Uint16(data[2:4])
	hwSize := data[4]
	protoSize := data[5]
	op := binary.BigEndian.Uint16(data[6:8])
	d.addNumber(layer, "arp.hw.type", "Hardware Type", int64(hwType), offset, 2)
	d.addNumberDisplay(layer, "arp.proto.type", "Protocol Type", int64(protoType), fmt.Sprintf("0x%04x", protoType), offset+2, 2)
	d.addNumber(layer, "arp.hw.size", "Hardware Size", int64(hwSize), offset+4, 1)
	d.addNumber(layer, "arp.proto.size", "Protocol Size", int64(protoSize), offset+5, 1)
	d.addNumber(layer, "arp.opcode", "Opcode", int64(op), offset+6, 2)
	srcMac := macString(data[8:14])
	dstMac := macString(data[18:24])
	srcIP := net.IP(data[14:18])
	dstIP := net.IP(data[24:28])
	d.addString(layer, "arp.src.hw_mac", "Sender MAC address", srcMac, offset+8, 6)
	d.addIP(layer, "arp.src.proto_ipv4", "Sender IP address", srcIP, offset+14, 4)
	d.addString(layer, "arp.dst.hw_mac", "Target MAC address", dstMac, offset+18, 6)
	d.addIP(layer, "arp.dst.proto_ipv4", "Target IP address", dstIP, offset+24, 4)
	d.packet.Src = srcIP.String()
	d.packet.Dst = dstIP.String()
	switch op {
	case 1:
		d.packet.Info = fmt.Sprintf("who-has %s", dstIP)
	case 2:
		d.packet.Info = fmt.Sprintf("%s is-at", srcIP)
	default:
		d.packet.Info = fmt.Sprintf("op=%d", op)
	}
}

func (d *packetDecoder) addData(payload []byte, offset int) {
	layer := d.addLayer("Data", "data")
	d.addNumber(layer, "data.len", "Length", int64(len(payload)), offset, 0)
	d.addBytes(layer, "data.data", "Data", payload, offset, len(payload))
	d.protocol("data")
}
