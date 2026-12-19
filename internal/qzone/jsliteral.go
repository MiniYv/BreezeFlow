package qzone

import (
	"errors"
	"fmt"
	"strconv"
)

// This file implements a small recursive-descent parser for the JavaScript
// OBJECT-LITERAL payloads that Qzone's legacy feeds3_html_more CGI returns.
//
// feeds3_html_more wraps its reply in `_Callback({ ... })` where the `data`
// value is a JavaScript object literal, not JSON: object keys are bare
// identifiers (`main`, `data`), strings use single quotes, escapes use the
// JavaScript form (`\xNN`, `\uNNNN`, `\/`), arrays may contain the literal
// `undefined` and trailing commas, and numbers/bools are bare tokens. No
// query parameter (outputhtmlfeed / format / callback) makes the CGI emit
// real JSON, so JSON.parse (and encoding/json) rejects the body.
//
// We therefore descend the literal as DATA — a parser can only ever produce a
// value, it never executes code. This matters because the body is remote and
// untrusted: we must not eval it, and we must not let it write to a __proto__
// key (prototype pollution). The parser handles exactly the subset the CGI
// emits and returns map[string]any / []any / string / float64 / bool / nil,
// mirroring what encoding/json produces so the result feeds Response.Raw
// unchanged.

// parseJsLiteral parses src starting at the first '{' or '[' and returns the
// decoded value plus the index just past it.
func parseJsLiteral(src []byte) (any, error) {
	p := jsLitParser{src: src}
	p.skipWS()
	v, err := p.parseValue()
	if err != nil {
		return nil, err
	}
	p.skipWS()
	return v, nil
}

type jsLitParser struct {
	src []byte
	i   int
}

func (p *jsLitParser) skipWS() {
	for p.i < len(p.src) {
		switch p.src[p.i] {
		case ' ', '\t', '\n', '\r', '\f', '\v':
			p.i++
		default:
			return
		}
	}
}

func (p *jsLitParser) parseValue() (any, error) {
	p.skipWS()
	if p.i >= len(p.src) {
		return nil, errors.New("qzone: unexpected end of JS literal")
	}
	switch c := p.src[p.i]; {
	case c == '{':
		return p.parseObject()
	case c == '[':
		return p.parseArray()
	case c == '"' || c == '\'':
		return p.parseString(c)
	default:
		return p.parseToken()
	}
}

// parseString parses a single- or double-quoted string with JS escapes.
func (p *jsLitParser) parseString(quote byte) (string, error) {
	p.i++ // opening quote
	out := make([]byte, 0, 32)
	for p.i < len(p.src) {
		c := p.src[p.i]
		if c == quote {
			p.i++
			return string(out), nil
		}
		if c != '\\' {
			out = append(out, c)
			p.i++
			continue
		}
		// c == '\\'
		if p.i+1 >= len(p.src) {
			return "", errors.New("qzone: trailing backslash in JS string")
		}
		e := p.src[p.i+1]
		switch e {
		case 'x':
			if p.i+3 >= len(p.src) {
				return "", errors.New("qzone: truncated \\x escape")
			}
			n, err := strconv.ParseUint(string(p.src[p.i+2:p.i+4]), 16, 8)
			if err != nil {
				return "", fmt.Errorf("qzone: bad \\x escape: %w", err)
			}
			out = append(out, byte(n))
			p.i += 4
		case 'u':
			if p.i+5 >= len(p.src) {
				return "", errors.New("qzone: truncated \\u escape")
			}
			n, err := strconv.ParseUint(string(p.src[p.i+2:p.i+6]), 16, 16)
			if err != nil {
				return "", fmt.Errorf("qzone: bad \\u escape: %w", err)
			}
			out = append(out, runeToUTF8(rune(n))...)
			p.i += 6
		default:
			var r byte
			switch e {
			case 'n':
				r = '\n'
			case 't':
				r = '\t'
			case 'r':
				r = '\r'
			case 'b':
				r = '\b'
			case 'f':
				r = '\f'
			case 'v':
				r = '\v'
			case '0':
				r = 0
			default:
				// \/ -> /, \' -> ', \" -> ", unknown -> the literal char.
				r = e
			}
			out = append(out, r)
			p.i += 2
		}
	}
	return "", errors.New("qzone: unterminated JS string")
}

func runeToUTF8(r rune) []byte {
	// Only needed for the BMP range the CGI emits; a full UTF-8 encoder.
	if r < 0x80 {
		return []byte{byte(r)}
	}
	if r < 0x800 {
		return []byte{byte(0xC0 | r>>6), byte(0x80 | r&0x3F)}
	}
	return []byte{byte(0xE0 | r>>12), byte(0x80 | r>>6&0x3F), byte(0x80 | r&0x3F)}
}

func isIdentByte(c byte) bool {
	return c == '_' || c == '$' ||
		(c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || (c >= '0' && c <= '9')
}

// parseKey parses an object key, either bare (ident) or quoted.
func (p *jsLitParser) parseKey() (string, error) {
	p.skipWS()
	if p.i >= len(p.src) {
		return "", errors.New("qzone: expected object key")
	}
	c := p.src[p.i]
	if c == '"' || c == '\'' {
		return p.parseString(c)
	}
	start := p.i
	for p.i < len(p.src) && isIdentByte(p.src[p.i]) {
		p.i++
	}
	if p.i == start {
		return "", errors.New("qzone: expected object key")
	}
	return string(p.src[start:p.i]), nil
}

func (p *jsLitParser) parseObject() (map[string]any, error) {
	p.i++ // '{'
	obj := map[string]any{}
	p.skipWS()
	if p.i < len(p.src) && p.src[p.i] == '}' {
		p.i++
		return obj, nil
	}
	for {
		key, err := p.parseKey()
		if err != nil {
			return nil, err
		}
		p.skipWS()
		if p.i >= len(p.src) || p.src[p.i] != ':' {
			return nil, errors.New("qzone: expected ':' in JS object")
		}
		p.i++
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		// Refuse __proto__ so a crafted payload cannot pollute the map.
		if key != "__proto__" {
			obj[key] = val
		}
		p.skipWS()
		if p.i >= len(p.src) {
			return nil, errors.New("qzone: unterminated JS object")
		}
		switch p.src[p.i] {
		case ',':
			p.i++
			p.skipWS()
			if p.i < len(p.src) && p.src[p.i] == '}' {
				p.i++ // trailing comma
				return obj, nil
			}
		case '}':
			p.i++
			return obj, nil
		default:
			return nil, errors.New("qzone: expected ',' or '}' in JS object")
		}
	}
}

func (p *jsLitParser) parseArray() ([]any, error) {
	p.i++ // '['
	arr := []any{}
	p.skipWS()
	if p.i < len(p.src) && p.src[p.i] == ']' {
		p.i++
		return arr, nil
	}
	for {
		val, err := p.parseValue()
		if err != nil {
			return nil, err
		}
		// A literal undefined in an array is an elided hole; skip it so the
		// result stays a dense []any (matching what a JSON array would give).
		if val != nil {
			arr = append(arr, val)
		}
		p.skipWS()
		if p.i >= len(p.src) {
			return nil, errors.New("qzone: unterminated JS array")
		}
		switch p.src[p.i] {
		case ',':
			p.i++
			p.skipWS()
			if p.i < len(p.src) && p.src[p.i] == ']' {
				p.i++ // trailing comma
				return arr, nil
			}
		case ']':
			p.i++
			return arr, nil
		default:
			return nil, errors.New("qzone: expected ',' or ']' in JS array")
		}
	}
}

// parseToken parses a bare number/bool/null/undefined token.
func (p *jsLitParser) parseToken() (any, error) {
	start := p.i
	for p.i < len(p.src) {
		c := p.src[p.i]
		if c == ',' || c == '}' || c == ']' || c == ':' || c == ' ' ||
			c == '\t' || c == '\n' || c == '\r' || c == '\f' || c == '\v' {
			break
		}
		p.i++
	}
	token := string(p.src[start:p.i])
	switch token {
	case "true":
		return true, nil
	case "false":
		return false, nil
	case "null", "undefined", "":
		return nil, nil
	}
	if n, err := strconv.ParseFloat(token, 64); err == nil {
		return n, nil
	}
	return nil, fmt.Errorf("qzone: unexpected JS token %q", token)
}
