package netmon

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"path"
	"regexp"
	"strconv"
	"strings"
)

// DisplayFilter is a parsed Wireshark-style display filter. An empty filter
// matches every packet.
type DisplayFilter struct {
	root filterNode
	expr string
}

// ParseDisplayFilter parses a Wireshark-style display filter expression.
//
// Supported syntax:
//
//	field == value, field != value, field > value, field < value, ...
//	field contains "text", field matches "regex"
//	protocol, not protocol, (expr), expr and expr, expr or expr
//
// Fields use Wireshark names such as ip.addr, ip.src, tcp.port, tcp.flags.syn,
// udp.port, http.request.method, dns.qry.name and
// tls.handshake.extensions_server_name. Bare protocol names (tcp, udp, http,
// dns, tls, arp, ip, ipv6, icmp, icmpv6) test for that layer.
func ParseDisplayFilter(expr string) (*DisplayFilter, error) {
	expr = strings.TrimSpace(expr)
	if expr == "" {
		return &DisplayFilter{}, nil
	}
	tokens, err := lexFilter(expr)
	if err != nil {
		return nil, err
	}
	parser := &filterParser{tokens: tokens}
	root, err := parser.parseOr()
	if err != nil {
		return nil, err
	}
	if tok := parser.peek(); tok.kind != ftEOF {
		return nil, fmt.Errorf("filter: unexpected token %q at position %d", tok.text, tok.pos)
	}
	return &DisplayFilter{root: root, expr: expr}, nil
}

// Match reports whether a decoded packet matches the filter.
func (f *DisplayFilter) Match(fields map[string][]fieldValue) bool {
	if f == nil || f.root == nil {
		return true
	}
	return f.root.match(fields)
}

// String returns the original expression.
func (f *DisplayFilter) String() string {
	if f == nil {
		return ""
	}
	return f.expr
}

// ---- lexer -------------------------------------------------------------

type ftokenKind int

const (
	ftEOF ftokenKind = iota
	ftIdent
	ftString
	ftLParen
	ftRParen
	ftOp
	ftAnd
	ftOr
	ftNot
)

type ftoken struct {
	kind ftokenKind
	text string
	pos  int
}

func lexFilter(expr string) ([]ftoken, error) {
	var tokens []ftoken
	for i := 0; i < len(expr); {
		c := expr[i]
		switch {
		case c == ' ' || c == '\t' || c == '\r' || c == '\n':
			i++
		case c == '(':
			tokens = append(tokens, ftoken{kind: ftLParen, text: "(", pos: i})
			i++
		case c == ')':
			tokens = append(tokens, ftoken{kind: ftRParen, text: ")", pos: i})
			i++
		case c == '"':
			value, next, err := lexFilterString(expr, i)
			if err != nil {
				return nil, err
			}
			tokens = append(tokens, ftoken{kind: ftString, text: value, pos: i})
			i = next
		case c == '=' && i+1 < len(expr) && expr[i+1] == '=':
			tokens = append(tokens, ftoken{kind: ftOp, text: "==", pos: i})
			i += 2
		case c == '!':
			if i+1 < len(expr) && expr[i+1] == '=' {
				tokens = append(tokens, ftoken{kind: ftOp, text: "!=", pos: i})
				i += 2
			} else {
				tokens = append(tokens, ftoken{kind: ftNot, text: "not", pos: i})
				i++
			}
		case c == '>' || c == '<':
			op := string(c)
			i++
			if i < len(expr) && expr[i] == '=' {
				op += "="
				i++
			}
			tokens = append(tokens, ftoken{kind: ftOp, text: op, pos: i - len(op)})
		case c == '&' && i+1 < len(expr) && expr[i+1] == '&':
			tokens = append(tokens, ftoken{kind: ftAnd, text: "and", pos: i})
			i += 2
		case c == '|' && i+1 < len(expr) && expr[i+1] == '|':
			tokens = append(tokens, ftoken{kind: ftOr, text: "or", pos: i})
			i += 2
		case isFilterWordChar(c):
			start := i
			for i < len(expr) && isFilterWordChar(expr[i]) {
				i++
			}
			word := expr[start:i]
			lower := strings.ToLower(word)
			switch lower {
			case "and":
				tokens = append(tokens, ftoken{kind: ftAnd, text: word, pos: start})
			case "or":
				tokens = append(tokens, ftoken{kind: ftOr, text: word, pos: start})
			case "not":
				tokens = append(tokens, ftoken{kind: ftNot, text: word, pos: start})
			case "contains", "matches", "eq", "ne", "gt", "lt", "ge", "le":
				tokens = append(tokens, ftoken{kind: ftOp, text: lower, pos: start})
			default:
				tokens = append(tokens, ftoken{kind: ftIdent, text: word, pos: start})
			}
		default:
			return nil, fmt.Errorf("filter: unexpected character %q at position %d", c, i)
		}
	}
	tokens = append(tokens, ftoken{kind: ftEOF, pos: len(expr)})
	return tokens, nil
}

func isFilterWordChar(c byte) bool {
	if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' {
		return true
	}
	switch c {
	case '.', '_', '-', ':', '/', '@', '%', '*', '?':
		return true
	}
	return false
}

func lexFilterString(expr string, start int) (string, int, error) {
	var b strings.Builder
	for i := start + 1; i < len(expr); i++ {
		c := expr[i]
		if c == '"' {
			return b.String(), i + 1, nil
		}
		if c == '\\' {
			if i+1 >= len(expr) {
				return "", 0, fmt.Errorf("filter: unterminated escape at position %d", i)
			}
			i++
			switch expr[i] {
			case 'n':
				b.WriteByte('\n')
			case 't':
				b.WriteByte('\t')
			case 'r':
				b.WriteByte('\r')
			case '\\':
				b.WriteByte('\\')
			case '"':
				b.WriteByte('"')
			default:
				b.WriteByte(expr[i])
			}
			continue
		}
		b.WriteByte(c)
	}
	return "", 0, fmt.Errorf("filter: unterminated string starting at position %d", start)
}

// ---- parser ------------------------------------------------------------

type filterParser struct {
	tokens []ftoken
	pos    int
}

func (p *filterParser) peek() ftoken {
	if p.pos >= len(p.tokens) {
		return ftoken{kind: ftEOF}
	}
	return p.tokens[p.pos]
}

func (p *filterParser) next() ftoken {
	tok := p.peek()
	if p.pos < len(p.tokens) {
		p.pos++
	}
	return tok
}

func (p *filterParser) parseOr() (filterNode, error) {
	left, err := p.parseAnd()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == ftOr {
		p.next()
		right, err := p.parseAnd()
		if err != nil {
			return nil, err
		}
		left = orFilter{left: left, right: right}
	}
	return left, nil
}

func (p *filterParser) parseAnd() (filterNode, error) {
	left, err := p.parseNot()
	if err != nil {
		return nil, err
	}
	for p.peek().kind == ftAnd {
		p.next()
		right, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		left = andFilter{left: left, right: right}
	}
	return left, nil
}

func (p *filterParser) parseNot() (filterNode, error) {
	if p.peek().kind == ftNot {
		p.next()
		node, err := p.parseNot()
		if err != nil {
			return nil, err
		}
		return notFilter{node: node}, nil
	}
	return p.parsePrimary()
}

func (p *filterParser) parsePrimary() (filterNode, error) {
	tok := p.next()
	switch tok.kind {
	case ftLParen:
		node, err := p.parseOr()
		if err != nil {
			return nil, err
		}
		if p.peek().kind != ftRParen {
			return nil, fmt.Errorf("filter: missing closing parenthesis")
		}
		p.next()
		return node, nil
	case ftIdent:
		field := strings.ToLower(tok.text)
		if p.peek().kind == ftOp {
			op := normalizeFilterOp(p.next().text)
			value := p.next()
			if value.kind != ftIdent && value.kind != ftString {
				return nil, fmt.Errorf("filter: expected a value after %q", op)
			}
			literal := parseFilterLiteral(value)
			node := compareFilter{field: field, op: op, literal: literal}
			if op == "matches" {
				re, err := regexp.Compile(literal.raw)
				if err != nil {
					return nil, fmt.Errorf("filter: invalid regular expression %q: %w", literal.raw, err)
				}
				node.regex = re
			}
			return node, nil
		}
		if p.peek().kind == ftIdent || p.peek().kind == ftString {
			return nil, fmt.Errorf("filter: expected an operator after field %q", field)
		}
		return existsFilter{field: field}, nil
	case ftEOF:
		return nil, errors.New("filter: unexpected end of expression")
	default:
		return nil, fmt.Errorf("filter: unexpected token %q at position %d", tok.text, tok.pos)
	}
}

func normalizeFilterOp(op string) string {
	switch strings.ToLower(op) {
	case "eq":
		return "=="
	case "ne":
		return "!="
	case "gt":
		return ">"
	case "lt":
		return "<"
	case "ge":
		return ">="
	case "le":
		return "<="
	default:
		return strings.ToLower(op)
	}
}

type filterLiteral struct {
	raw      string
	isNumber bool
	number   int64
	isIP     bool
	ip       net.IP
	isCIDR   bool
	network  *net.IPNet
}

func parseFilterLiteral(tok ftoken) filterLiteral {
	lit := filterLiteral{raw: tok.text}
	if tok.kind == ftString {
		return lit
	}
	if n, err := strconv.ParseInt(tok.text, 0, 64); err == nil {
		lit.isNumber = true
		lit.number = n
		return lit
	}
	if ip, network, err := net.ParseCIDR(tok.text); err == nil {
		lit.isIP, lit.ip = true, ip
		lit.isCIDR, lit.network = true, network
		return lit
	}
	if ip := net.ParseIP(tok.text); ip != nil {
		lit.isIP, lit.ip = true, ip
	}
	return lit
}

// ---- evaluation --------------------------------------------------------

type filterNode interface {
	match(fields map[string][]fieldValue) bool
}

type andFilter struct{ left, right filterNode }

func (f andFilter) match(fields map[string][]fieldValue) bool {
	return f.left.match(fields) && f.right.match(fields)
}

type orFilter struct{ left, right filterNode }

func (f orFilter) match(fields map[string][]fieldValue) bool {
	return f.left.match(fields) || f.right.match(fields)
}

type notFilter struct{ node filterNode }

func (f notFilter) match(fields map[string][]fieldValue) bool {
	return !f.node.match(fields)
}

type existsFilter struct{ field string }

func (f existsFilter) match(fields map[string][]fieldValue) bool {
	for _, value := range fields[f.field] {
		if valueTruthy(value) {
			return true
		}
	}
	return false
}

type compareFilter struct {
	field   string
	op      string
	literal filterLiteral
	regex   *regexp.Regexp
}

func (f compareFilter) match(fields map[string][]fieldValue) bool {
	values := fields[f.field]
	if f.op == "contains" || f.op == "matches" {
		// Wireshark's `tcp contains "..."` searches the TCP segment data.
		switch f.field {
		case "tcp", "udp":
			values = fields[f.field+".payload"]
		case "http":
			values = fields["http.payload"]
		}
	}
	if len(values) == 0 {
		return false
	}

	switch f.op {
	case "==":
		for _, value := range values {
			if valueEqual(value, f.literal) {
				return true
			}
		}
		return false
	case "!=":
		for _, value := range values {
			if valueEqual(value, f.literal) {
				return false
			}
		}
		return true
	case ">", "<", ">=", "<=":
		for _, value := range values {
			if valueCompare(value, f.literal, f.op) {
				return true
			}
		}
		return false
	case "contains":
		for _, value := range values {
			if valueContains(value, f.literal) {
				return true
			}
		}
		return false
	case "matches":
		for _, value := range values {
			if f.regex != nil && f.regex.MatchString(valueString(value)) {
				return true
			}
		}
		return false
	default:
		return false
	}
}

func valueTruthy(v fieldValue) bool {
	switch v.kind {
	case fieldNumber:
		return v.num != 0
	case fieldString:
		return v.str != ""
	case fieldIP:
		return v.ip != nil
	case fieldBytes:
		return len(v.data) > 0
	default:
		return false
	}
}

func valueEqual(v fieldValue, lit filterLiteral) bool {
	switch v.kind {
	case fieldNumber:
		if lit.isNumber {
			return v.num == lit.number
		}
		return strconv.FormatInt(v.num, 10) == lit.raw
	case fieldString:
		return v.str == lit.raw
	case fieldIP:
		return ipMatchesLiteral(v.ip, lit)
	case fieldBytes:
		return string(v.data) == lit.raw
	default:
		return false
	}
}

// ipMatchesLiteral compares an IP against an exact address, a CIDR block, or
// an address pattern with octet wildcards (for example 172.17.0.*).
func ipMatchesLiteral(ip net.IP, lit filterLiteral) bool {
	if ip == nil {
		return false
	}
	if lit.isCIDR {
		return lit.network.Contains(ip)
	}
	if lit.isIP {
		return ip.Equal(lit.ip)
	}
	if strings.ContainsAny(lit.raw, "*?") {
		if match, err := path.Match(lit.raw, ip.String()); err == nil {
			return match
		}
		return false
	}
	return ip.String() == lit.raw
}

func valueCompare(v fieldValue, lit filterLiteral, op string) bool {
	switch v.kind {
	case fieldNumber:
		other := int64(0)
		if lit.isNumber {
			other = lit.number
		} else if n, err := strconv.ParseInt(lit.raw, 0, 64); err == nil {
			other = n
		} else {
			return false
		}
		switch op {
		case ">":
			return v.num > other
		case "<":
			return v.num < other
		case ">=":
			return v.num >= other
		case "<=":
			return v.num <= other
		}
	case fieldString:
		result := strings.Compare(v.str, lit.raw)
		switch op {
		case ">":
			return result > 0
		case "<":
			return result < 0
		case ">=":
			return result >= 0
		case "<=":
			return result <= 0
		}
	case fieldIP:
		if v.ip == nil || lit.ip == nil {
			return false
		}
		result := bytes.Compare(v.ip.To16(), lit.ip.To16())
		switch op {
		case ">":
			return result > 0
		case "<":
			return result < 0
		case ">=":
			return result >= 0
		case "<=":
			return result <= 0
		}
	}
	return false
}

func valueContains(v fieldValue, lit filterLiteral) bool {
	switch v.kind {
	case fieldString:
		return strings.Contains(v.str, lit.raw)
	case fieldBytes:
		return bytes.Contains(v.data, []byte(lit.raw))
	case fieldNumber:
		return strings.Contains(strconv.FormatInt(v.num, 10), lit.raw)
	case fieldIP:
		return v.ip != nil && strings.Contains(v.ip.String(), lit.raw)
	default:
		return false
	}
}

func valueString(v fieldValue) string {
	switch v.kind {
	case fieldString:
		return v.str
	case fieldBytes:
		return string(v.data)
	case fieldNumber:
		return strconv.FormatInt(v.num, 10)
	case fieldIP:
		if v.ip != nil {
			return v.ip.String()
		}
	}
	return ""
}
