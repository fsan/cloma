package netmon

import (
	"encoding/binary"
	"fmt"
	"net"
	"strconv"
	"strings"
)

// decodeApplication tries to decode a well-known application protocol from a
// transport payload. It returns true when a layer was added and the packet
// protocol/info were set.
func (d *packetDecoder) decodeApplication(transport string, payload []byte, offset, sport, dport int) bool {
	if len(payload) == 0 {
		return false
	}

	if (transport == "udp" && isDNSPort(sport, dport)) || (transport == "tcp" && (sport == 53 || dport == 53)) {
		if d.decodeDNSDetail(transport, payload, offset) {
			return true
		}
	}
	if looksTLS(payload) && d.decodeTLSDetail(payload, offset) {
		return true
	}
	if looksHTTP(payload) || (transport == "tcp" && isHTTPPort(sport, dport)) {
		if d.decodeHTTPDetail(payload, offset) {
			return true
		}
	}
	return false
}

func isDNSPort(sport, dport int) bool {
	return sport == 53 || dport == 53 || sport == 5353 || dport == 5353
}

func isHTTPPort(sport, dport int) bool {
	switch sport {
	case 80, 8000, 8080, 3128, 8888:
		return true
	}
	switch dport {
	case 80, 8000, 8080, 3128, 8888:
		return true
	}
	return false
}

func looksHTTP(payload []byte) bool {
	if len(payload) > 0 && payload[0] == 'H' {
		return strings.HasPrefix(string(payload), "HTTP/")
	}
	limit := len(payload)
	if limit > 16 {
		limit = 16
	}
	line := string(payload[:limit])
	for _, method := range []string{"GET ", "POST ", "PUT ", "DELETE ", "HEAD ", "OPTIONS ", "PATCH ", "CONNECT ", "TRACE "} {
		if strings.HasPrefix(line, method) {
			return true
		}
	}
	return false
}

func isHTTPMethod(method string) bool {
	switch method {
	case "GET", "POST", "PUT", "DELETE", "HEAD", "OPTIONS", "PATCH", "CONNECT", "TRACE":
		return true
	default:
		return false
	}
}

// ---- HTTP --------------------------------------------------------------

func (d *packetDecoder) decodeHTTPDetail(payload []byte, offset int) bool {
	text := string(payload)
	headerEnd := strings.Index(text, "\r\n\r\n")
	separator := 4
	if headerEnd < 0 {
		headerEnd = strings.Index(text, "\n\n")
		separator = 2
	}
	headerText := text
	bodyStart := len(payload)
	if headerEnd >= 0 {
		headerText = text[:headerEnd]
		bodyStart = headerEnd + separator
	}

	lines := splitHTTPLines(headerText)
	if len(lines) == 0 {
		return false
	}
	first := lines[0]
	fields := strings.Fields(first)
	if len(fields) < 2 {
		return false
	}

	request := false
	method, uri, version := "", "", ""
	statusCode := 0
	statusPhrase := ""
	switch {
	case len(fields) >= 3 && strings.HasPrefix(fields[2], "HTTP/") && isHTTPMethod(fields[0]):
		request = true
		method, uri, version = fields[0], fields[1], fields[2]
	case strings.HasPrefix(fields[0], "HTTP/"):
		version = fields[0]
		if len(fields) >= 2 {
			statusCode, _ = strconv.Atoi(fields[1])
		}
		if len(fields) >= 3 {
			statusPhrase = strings.Join(fields[2:], " ")
		}
	default:
		return false
	}

	layer := d.addLayer("Hypertext Transfer Protocol", "http")
	d.present("http")
	d.alias("http.payload", fieldValue{kind: fieldBytes, data: append([]byte(nil), payload...)})
	d.protocol("http")
	d.packet.Protocol = "HTTP"

	if request {
		d.addString(layer, "http.request.method", "Request Method", method, offset, len(method))
		d.addString(layer, "http.request.uri", "Request URI", uri, offset+len(method)+1, len(uri))
		d.addString(layer, "http.request.version", "Request Version", version, offset+len(method)+len(uri)+2, len(version))
		d.packet.Info = method + " " + uri
	} else {
		d.addString(layer, "http.response.version", "Response Version", version, offset, len(version))
		d.addNumber(layer, "http.response.code", "Status Code", int64(statusCode), offset+len(version)+1, 3)
		d.addString(layer, "http.response.phrase", "Response Phrase", statusPhrase, offset+len(version)+4, len(statusPhrase))
		d.packet.Info = first
	}

	// Parse headers and keep cursor offsets for highlighting.
	cursor := len(first) + 1
	headers := make(map[string]string)
	for _, line := range lines[1:] {
		line = strings.TrimSpace(line)
		if line == "" {
			cursor++
			continue
		}
		idx := strings.Index(line, ":")
		if idx <= 0 {
			cursor += len(line) + 1
			continue
		}
		name := strings.TrimSpace(line[:idx])
		value := strings.TrimSpace(line[idx+1:])
		headers[strings.ToLower(name)] = value
		lineOffset := -1
		if cursor <= len(payload) {
			if found := strings.Index(text[cursor:], line); found >= 0 {
				lineOffset = cursor + found
			}
		}
		if lineOffset < 0 {
			lineOffset = 0
		}
		d.addString(layer, "http.header."+strings.ToLower(name), "Header: "+name, value, offset+lineOffset, len(line))
		cursor += len(line) + 1
	}

	if host := headers["host"]; host != "" {
		d.addString(layer, "http.host", "Host", host, 0, 0)
	}
	if ua := headers["user-agent"]; ua != "" {
		d.addString(layer, "http.user_agent", "User-Agent", ua, 0, 0)
	}
	if ct := headers["content-type"]; ct != "" {
		d.addString(layer, "http.content_type", "Content-Type", ct, 0, 0)
	}
	if referer := headers["referer"]; referer != "" {
		d.addString(layer, "http.referer", "Referer", referer, 0, 0)
	}
	if cookie := headers["cookie"]; cookie != "" {
		d.addString(layer, "http.cookie", "Cookie", cookie, 0, 0)
	}
	if request {
		fullURI := uri
		if !strings.HasPrefix(uri, "http://") && !strings.HasPrefix(uri, "https://") {
			if host := headers["host"]; host != "" {
				fullURI = "http://" + host + uri
			}
		}
		d.addString(layer, "http.request.full_uri", "Full request URI", fullURI, 0, 0)
	}

	if bodyStart < len(payload) {
		body := payload[bodyStart:]
		d.addBytes(layer, "http.file_data", "File Data", body, offset+bodyStart, len(body))
		if mostlyPrintable(body) {
			textLayer := d.addLayer("Line-based text data", "text")
			preview := body
			if len(preview) > 2000 {
				preview = preview[:2000]
			}
			d.addString(textLayer, "text.data", "Data", string(preview), offset+bodyStart, len(body))
			d.protocol("text")
		}
	}
	return true
}

func splitHTTPLines(text string) []string {
	if text == "" {
		return nil
	}
	lines := strings.Split(text, "\n")
	for i := range lines {
		lines[i] = strings.TrimSuffix(lines[i], "\r")
	}
	return lines
}

func mostlyPrintable(b []byte) bool {
	if len(b) == 0 {
		return false
	}
	printable := 0
	for _, c := range b {
		if c >= 0x20 && c < 0x7f || c == '\r' || c == '\n' || c == '\t' {
			printable++
		}
	}
	return printable*100/len(b) >= 85
}

// ---- DNS ---------------------------------------------------------------

func (d *packetDecoder) decodeDNSDetail(transport string, payload []byte, offset int) bool {
	msg := payload
	base := offset
	if transport == "tcp" {
		if len(payload) < 2 {
			return false
		}
		length := int(binary.BigEndian.Uint16(payload[:2]))
		if length < 12 || length+2 > len(payload) {
			return false
		}
		msg = payload[2 : 2+length]
		base += 2
	}
	if len(msg) < 12 {
		return false
	}

	id := binary.BigEndian.Uint16(msg[0:2])
	flags := binary.BigEndian.Uint16(msg[2:4])
	qd := int(binary.BigEndian.Uint16(msg[4:6]))
	an := int(binary.BigEndian.Uint16(msg[6:8]))
	ns := int(binary.BigEndian.Uint16(msg[8:10]))
	ar := int(binary.BigEndian.Uint16(msg[10:12]))
	if qd > 100 || an > 100 || ns > 100 || ar > 100 {
		return false
	}

	response := flags&0x8000 != 0
	name := "Domain Name System (query)"
	if response {
		name = "Domain Name System (response)"
	}
	layer := d.addLayer(name, "dns")
	d.present("dns")
	d.protocol("dns")
	d.packet.Protocol = "DNS"

	d.addNumberDisplay(layer, "dns.id", "Transaction ID", int64(id), fmt.Sprintf("0x%04x", id), base, 2)
	d.addNumber(layer, "dns.flags.response", "Response", boolInt(response), base+2, 1)
	d.addNumber(layer, "dns.flags.opcode", "Opcode", int64((flags>>11)&0x0f), base+2, 1)
	d.addNumber(layer, "dns.flags.rcode", "Response Code", int64(flags&0x0f), base+3, 1)
	d.addNumber(layer, "dns.count.queries", "Questions", int64(qd), base+4, 2)
	d.addNumber(layer, "dns.count.answers", "Answer RRs", int64(an), base+6, 2)
	d.addNumber(layer, "dns.count.authority", "Authority RRs", int64(ns), base+8, 2)
	d.addNumber(layer, "dns.count.additional", "Additional RRs", int64(ar), base+10, 2)

	pos := 12
	var queryNames []string
	var answers []string

	for i := 0; i < qd; i++ {
		qname, next, ok := dnsName(msg, pos)
		if !ok || next+4 > len(msg) {
			break
		}
		qtype := int(binary.BigEndian.Uint16(msg[next : next+2]))
		qclass := int(binary.BigEndian.Uint16(msg[next+2 : next+4]))
		d.addString(layer, "dns.qry.name", "Name", qname, base+pos, next-pos)
		d.addNumberDisplay(layer, "dns.qry.type", "Type", int64(qtype), dnsTypeName(qtype), base+next, 2)
		d.addNumber(layer, "dns.qry.class", "Class", int64(qclass), base+next+2, 2)
		queryNames = append(queryNames, qname)
		pos = next + 4
	}

	for i := 0; i < an; i++ {
		rname, next, ok := dnsName(msg, pos)
		if !ok || next+10 > len(msg) {
			break
		}
		rtype := int(binary.BigEndian.Uint16(msg[next : next+2]))
		ttl := binary.BigEndian.Uint32(msg[next+4 : next+8])
		rdlen := int(binary.BigEndian.Uint16(msg[next+8 : next+10]))
		rdata := next + 10
		if rdata+rdlen > len(msg) {
			break
		}
		d.addString(layer, "dns.resp.name", "Name", rname, base+pos, next-pos)
		d.addNumberDisplay(layer, "dns.resp.type", "Type", int64(rtype), dnsTypeName(rtype), base+next, 2)
		d.addNumber(layer, "dns.resp.ttl", "TTL", int64(ttl), base+next+4, 4)
		switch rtype {
		case 1:
			if rdlen == 4 {
				ip := net.IP(msg[rdata : rdata+4])
				d.addIP(layer, "dns.a", "Address", ip, base+rdata, 4)
				answers = append(answers, ip.String())
			}
		case 28:
			if rdlen == 16 {
				ip := net.IP(msg[rdata : rdata+16])
				d.addIP(layer, "dns.aaaa", "Address", ip, base+rdata, 16)
				answers = append(answers, ip.String())
			}
		case 5:
			if cname, _, ok := dnsName(msg, rdata); ok {
				d.addString(layer, "dns.cname", "CNAME", cname, base+rdata, rdlen)
				answers = append(answers, cname)
			}
		}
		pos = rdata + rdlen
	}

	if response {
		d.packet.Info = fmt.Sprintf("Standard query response 0x%04x", id)
		if len(queryNames) > 0 {
			d.packet.Info += " " + queryNames[0]
		}
		if len(answers) > 0 {
			d.packet.Info += " " + strings.Join(answers, ", ")
		}
	} else {
		d.packet.Info = fmt.Sprintf("Standard query 0x%04x", id)
		if len(queryNames) > 0 {
			d.packet.Info += " " + queryNames[0]
		}
	}
	return true
}

func boolInt(v bool) int64 {
	if v {
		return 1
	}
	return 0
}

func dnsName(msg []byte, off int) (string, int, bool) {
	if off < 0 || off >= len(msg) {
		return "", 0, false
	}
	var labels []string
	next := off
	jumped := false
	hops := 0
	for {
		if off >= len(msg) || hops > 20 {
			return "", 0, false
		}
		length := int(msg[off])
		if length == 0 {
			if !jumped {
				next = off + 1
			}
			break
		}
		if length&0xc0 == 0xc0 {
			if off+1 >= len(msg) {
				return "", 0, false
			}
			ptr := (length&0x3f)<<8 | int(msg[off+1])
			if !jumped {
				next = off + 2
				jumped = true
			}
			off = ptr
			hops++
			continue
		}
		if length > 63 || off+1+length > len(msg) {
			return "", 0, false
		}
		labels = append(labels, string(msg[off+1:off+1+length]))
		off += 1 + length
	}
	if len(labels) == 0 {
		return ".", next, true
	}
	return strings.Join(labels, "."), next, true
}

func dnsTypeName(qtype int) string {
	switch qtype {
	case 1:
		return "A"
	case 2:
		return "NS"
	case 5:
		return "CNAME"
	case 6:
		return "SOA"
	case 12:
		return "PTR"
	case 15:
		return "MX"
	case 16:
		return "TXT"
	case 28:
		return "AAAA"
	case 33:
		return "SRV"
	case 41:
		return "OPT"
	case 65:
		return "HTTPS"
	default:
		return fmt.Sprintf("TYPE%d", qtype)
	}
}

// ---- TLS ---------------------------------------------------------------

func looksTLS(payload []byte) bool {
	if len(payload) < 5 {
		return false
	}
	if payload[0] < 20 || payload[0] > 23 {
		return false
	}
	return payload[1] == 0x03 && payload[2] >= 0x01 && payload[2] <= 0x04
}

func (d *packetDecoder) decodeTLSDetail(payload []byte, offset int) bool {
	if len(payload) < 5 {
		return false
	}
	contentType := payload[0]
	version := binary.BigEndian.Uint16(payload[1:3])
	length := int(binary.BigEndian.Uint16(payload[3:5]))
	if contentType < 20 || contentType > 23 || version>>8 != 3 {
		return false
	}

	layer := d.addLayer("Transport Layer Security", "tls")
	d.present("tls")
	d.protocol("tls")
	d.packet.Protocol = "TLS"

	d.addNumberDisplay(layer, "tls.record.content_type", "Content Type", int64(contentType), tlsContentTypeName(contentType), offset, 1)
	d.addNumberDisplay(layer, "tls.record.version", "Version", int64(version), fmt.Sprintf("0x%04x", version), offset+1, 2)
	d.addNumber(layer, "tls.record.length", "Length", int64(length), offset+3, 2)
	info := tlsContentTypeName(contentType)

	if contentType == 22 && len(payload) >= 9 {
		handshakeType := payload[5]
		handshakeLen := int(payload[6])<<16 | int(payload[7])<<8 | int(payload[8])
		d.addNumberDisplay(layer, "tls.handshake.type", "Handshake Type", int64(handshakeType), tlsHandshakeName(handshakeType), offset+5, 1)
		d.addNumber(layer, "tls.handshake.length", "Handshake Length", int64(handshakeLen), offset+6, 3)
		info = tlsHandshakeName(handshakeType)
		if handshakeType == 1 && len(payload) >= 9+handshakeLen {
			if sni, sniOffset, sniLen, ok := tlsClientHelloSNI(payload[9:9+handshakeLen], offset+9); ok {
				d.addString(layer, "tls.handshake.extensions_server_name", "Server Name Indication", sni, sniOffset, sniLen)
				info += " (SNI=" + sni + ")"
			}
		}
	} else if contentType == 23 && len(payload) > 5 {
		d.addBytes(layer, "tls.app_data", "Application Data", payload[5:], offset+5, len(payload)-5)
	}

	d.packet.Info = info
	return true
}

func tlsContentTypeName(contentType byte) string {
	switch contentType {
	case 20:
		return "Change Cipher Spec"
	case 21:
		return "Alert"
	case 22:
		return "Handshake"
	case 23:
		return "Application Data"
	default:
		return fmt.Sprintf("Content Type %d", contentType)
	}
}

func tlsHandshakeName(handshakeType byte) string {
	switch handshakeType {
	case 1:
		return "Client Hello"
	case 2:
		return "Server Hello"
	case 11:
		return "Certificate"
	case 12:
		return "Server Key Exchange"
	case 13:
		return "Certificate Request"
	case 14:
		return "Server Hello Done"
	case 15:
		return "Certificate Verify"
	case 16:
		return "Client Key Exchange"
	case 20:
		return "Finished"
	default:
		return fmt.Sprintf("Handshake Type %d", handshakeType)
	}
}

// tlsClientHelloSNI walks a ClientHello body (starting at the client version)
// and returns the first server_name entry.
func tlsClientHelloSNI(data []byte, base int) (string, int, int, bool) {
	if len(data) < 34 {
		return "", 0, 0, false
	}
	pos := 34 // 2-byte version + 32-byte random
	if pos >= len(data) {
		return "", 0, 0, false
	}
	sessionLen := int(data[pos])
	pos++
	if pos+sessionLen > len(data) {
		return "", 0, 0, false
	}
	pos += sessionLen

	if pos+2 > len(data) {
		return "", 0, 0, false
	}
	cipherLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	pos += 2 + cipherLen
	if pos > len(data) {
		return "", 0, 0, false
	}
	if pos+1 > len(data) {
		return "", 0, 0, false
	}
	compressionLen := int(data[pos])
	pos += 1 + compressionLen
	if pos > len(data) {
		return "", 0, 0, false
	}
	if pos+2 > len(data) {
		return "", 0, 0, false
	}
	extensionsLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
	pos += 2
	end := pos + extensionsLen
	if end > len(data) {
		end = len(data)
	}

	for pos+4 <= end {
		extType := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		extLen := int(binary.BigEndian.Uint16(data[pos+2 : pos+4]))
		dataStart := pos + 4
		dataEnd := dataStart + extLen
		if dataEnd > end {
			return "", 0, 0, false
		}
		if extType == 0 {
			p := dataStart
			if p+2 > dataEnd {
				return "", 0, 0, false
			}
			listLen := int(binary.BigEndian.Uint16(data[p : p+2]))
			p += 2
			listEnd := p + listLen
			if listEnd > dataEnd {
				listEnd = dataEnd
			}
			for p+3 <= listEnd {
				nameType := data[p]
				nameLen := int(binary.BigEndian.Uint16(data[p+1 : p+3]))
				p += 3
				if p+nameLen > listEnd {
					return "", 0, 0, false
				}
				if nameType == 0 {
					return string(data[p : p+nameLen]), base + p, nameLen, true
				}
				p += nameLen
			}
		}
		pos = dataEnd
	}
	return "", 0, 0, false
}
