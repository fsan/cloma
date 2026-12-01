package netmon

import (
	"encoding/binary"
	"errors"
	"fmt"
	"io"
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
			packet := decodePacketSummary(info.linkType, data, int(count), rec.timestamp(info.nano), int(rec.origLen))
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

// ErrPacketNotFound is returned when a requested frame number does not exist.
var ErrPacketNotFound = errors.New("packet not found in capture")

// DecodePcapPacket returns the full decoded detail for one 1-based frame
// number, including the protocol tree and hex dump.
func DecodePcapPacket(path string, number int) (*PacketDetail, error) {
	if number < 1 {
		return nil, fmt.Errorf("packet number must be 1 or greater")
	}
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()

	info, err := readPcapHeader(f)
	if err != nil {
		return nil, err
	}
	var count int64
	for {
		rec, err := readPcapRecordHeader(f, info.order)
		if errors.Is(err, io.EOF) || errors.Is(err, errTruncatedPcap) {
			break
		}
		if err != nil {
			return nil, err
		}
		if rec.inclLen > maxPcapRecordSize {
			return nil, fmt.Errorf("pcap record %d is too large (%d bytes)", count+1, rec.inclLen)
		}
		count++
		if count == int64(number) {
			data := make([]byte, rec.inclLen)
			if _, err := io.ReadFull(f, data); err != nil {
				return nil, fmt.Errorf("failed to read packet %d: %w", number, err)
			}
			detail := decodePacketDetail(info.linkType, data, number, rec.timestamp(info.nano), int(rec.origLen))
			return &detail, nil
		}
		if _, err := io.CopyN(io.Discard, f, int64(rec.inclLen)); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return nil, err
		}
	}
	return nil, ErrPacketNotFound
}

// ScanPcapFiltered decodes every packet in a capture, applies a display filter
// and returns up to limit matching summaries. It also reports the total frame
// count and the number of matching frames.
func ScanPcapFiltered(path string, filter *DisplayFilter, limit int) ([]Packet, int64, int64, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, 0, 0, err
	}
	defer f.Close()

	info, err := readPcapHeader(f)
	if err != nil {
		return nil, 0, 0, err
	}
	if limit <= 0 {
		limit = 500
	}
	packets := make([]Packet, 0, minInt(limit, 64))
	var total, matched int64

	for {
		rec, err := readPcapRecordHeader(f, info.order)
		if errors.Is(err, io.EOF) || errors.Is(err, errTruncatedPcap) {
			break
		}
		if err != nil {
			return packets, total, matched, err
		}
		if rec.inclLen > maxPcapRecordSize {
			return packets, total, matched, fmt.Errorf("pcap record %d is too large (%d bytes)", total+1, rec.inclLen)
		}
		data := make([]byte, rec.inclLen)
		if _, err := io.ReadFull(f, data); err != nil {
			if errors.Is(err, io.EOF) || errors.Is(err, io.ErrUnexpectedEOF) {
				break
			}
			return packets, total, matched, err
		}
		total++
		detail := decodePacketInternal(info.linkType, data, int(total), rec.timestamp(info.nano), int(rec.origLen), false)
		if filter != nil && !filter.Match(detail.Fields) {
			continue
		}
		matched++
		if len(packets) < limit {
			packets = append(packets, detail.Packet)
		}
	}
	return packets, total, matched, nil
}

func minInt(a, b int) int {
	if a < b {
		return a
	}
	return b
}

// decodePacket decodes one link-layer frame into a packet summary.
func decodePacket(linkType uint32, data []byte) Packet {
	return decodePacketSummary(linkType, data, 0, time.Time{}, len(data))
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
