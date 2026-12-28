package main

import (
	"encoding/json"
	"errors"
	"go/parser"
	"go/token"
	"io"
	"strings"
	"unicode/utf8"
)

const maxDeliveryJSONDepth = 10000

var (
	errDeliveryEmptyFormat       = errors.New("delivery format is empty")
	errDeliveryEmptyText         = errors.New("delivery text is empty")
	errDeliveryUnsupportedFormat = errors.New("unsupported delivery format")
	errDeliveryInvalidUTF8       = errors.New("delivery text is not valid utf-8")
	errDeliveryInvalidJSON       = errors.New("delivery json is invalid")
	errDeliveryJSONTopLevel      = errors.New("delivery json must be a non-empty object or array")
	errDeliveryJSONDuplicateKey  = errors.New("delivery json contains duplicate object keys")
	errDeliveryJSONTrailingData  = errors.New("delivery json contains trailing data")
	errDeliveryInvalidGo         = errors.New("delivery go source is invalid")
	errDeliveryGoNoDecls         = errors.New("delivery go source has no declarations")
)

func validateDelivery(format, text string) error {
	normFormat := strings.ToLower(strings.TrimSpace(format))
	if format == "" {
		normFormat = "text"
	} else if normFormat == "" {
		return errDeliveryEmptyFormat
	}
	if strings.TrimSpace(text) == "" {
		return errDeliveryEmptyText
	}
	switch normFormat {
	case "text":
		return nil
	case "json":
		if !utf8.ValidString(text) {
			return errDeliveryInvalidUTF8
		}
		return validateJSONDelivery(text)
	case "go":
		if !utf8.ValidString(text) {
			return errDeliveryInvalidUTF8
		}
		return validateGoDelivery(text)
	default:
		return errDeliveryUnsupportedFormat
	}
}

func validateJSONDelivery(text string) error {
	if hasUnpairedJSONSurrogate(text) {
		return errDeliveryInvalidUTF8
	}

	dec := json.NewDecoder(strings.NewReader(text))
	dec.UseNumber()

	tok, err := dec.Token()
	if err != nil {
		return errDeliveryInvalidJSON
	}
	delim, ok := tok.(json.Delim)
	if !ok {
		return errDeliveryJSONTopLevel
	}

	var count int
	switch delim {
	case '{':
		count, err = validateJSONObject(dec, 1)
	case '[':
		count, err = validateJSONArray(dec, 1)
	default:
		return errDeliveryInvalidJSON
	}
	if err != nil {
		return err
	}
	if count == 0 {
		return errDeliveryJSONTopLevel
	}

	if _, err := dec.Token(); err != io.EOF {
		return errDeliveryJSONTrailingData
	}
	if !json.Valid([]byte(text)) {
		return errDeliveryInvalidJSON
	}
	return nil
}

func validateJSONObject(dec *json.Decoder, depth int) (int, error) {
	if depth > maxDeliveryJSONDepth {
		return 0, errDeliveryInvalidJSON
	}
	seen := make(map[string]struct{})
	count := 0
	for dec.More() {
		keyTok, err := dec.Token()
		if err != nil {
			return 0, errDeliveryInvalidJSON
		}
		key, ok := keyTok.(string)
		if !ok {
			return 0, errDeliveryInvalidJSON
		}
		if _, dup := seen[key]; dup {
			return 0, errDeliveryJSONDuplicateKey
		}
		seen[key] = struct{}{}

		valTok, err := dec.Token()
		if err != nil {
			return 0, errDeliveryInvalidJSON
		}
		if err := validateJSONToken(dec, valTok, depth+1); err != nil {
			return 0, err
		}
		count++
	}
	endTok, err := dec.Token()
	if err != nil {
		return 0, errDeliveryInvalidJSON
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != '}' {
		return 0, errDeliveryInvalidJSON
	}
	return count, nil
}

func validateJSONArray(dec *json.Decoder, depth int) (int, error) {
	if depth > maxDeliveryJSONDepth {
		return 0, errDeliveryInvalidJSON
	}
	count := 0
	for dec.More() {
		valTok, err := dec.Token()
		if err != nil {
			return 0, errDeliveryInvalidJSON
		}
		if err := validateJSONToken(dec, valTok, depth+1); err != nil {
			return 0, err
		}
		count++
	}
	endTok, err := dec.Token()
	if err != nil {
		return 0, errDeliveryInvalidJSON
	}
	if delim, ok := endTok.(json.Delim); !ok || delim != ']' {
		return 0, errDeliveryInvalidJSON
	}
	return count, nil
}

func validateJSONToken(dec *json.Decoder, tok json.Token, depth int) error {
	switch v := tok.(type) {
	case json.Delim:
		switch v {
		case '{':
			_, err := validateJSONObject(dec, depth)
			return err
		case '[':
			_, err := validateJSONArray(dec, depth)
			return err
		default:
			return errDeliveryInvalidJSON
		}
	case string, json.Number, bool, nil:
		return nil
	default:
		return errDeliveryInvalidJSON
	}
}

func hasUnpairedJSONSurrogate(s string) bool {
	inString := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if !inString {
			if c == '"' {
				inString = true
			}
			continue
		}
		if c == '"' {
			inString = false
			continue
		}
		if c != '\\' {
			continue
		}
		if i+1 >= len(s) {
			return false
		}
		if s[i+1] != 'u' {
			i++
			continue
		}
		if i+6 > len(s) {
			return false
		}
		r, ok := parseJSONHex4(s[i+2 : i+6])
		if !ok {
			i++
			continue
		}
		i += 5
		if r >= 0xD800 && r <= 0xDBFF {
			if i+6 >= len(s) || s[i+1] != '\\' || s[i+2] != 'u' {
				return true
			}
			low, ok := parseJSONHex4(s[i+3 : i+7])
			if !ok || low < 0xDC00 || low > 0xDFFF {
				return true
			}
			i += 6
		} else if r >= 0xDC00 && r <= 0xDFFF {
			return true
		}
	}
	return false
}

func parseJSONHex4(s string) (uint16, bool) {
	if len(s) != 4 {
		return 0, false
	}
	var v uint16
	for i := 0; i < 4; i++ {
		c := s[i]
		var d uint16
		switch {
		case c >= '0' && c <= '9':
			d = uint16(c - '0')
		case c >= 'a' && c <= 'f':
			d = uint16(c-'a') + 10
		case c >= 'A' && c <= 'F':
			d = uint16(c-'A') + 10
		default:
			return 0, false
		}
		v = (v << 4) | d
	}
	return v, true
}

func validateGoDelivery(text string) error {
	fset := token.NewFileSet()
	file, err := parser.ParseFile(fset, "delivery.go", text, parser.SkipObjectResolution)
	if err != nil {
		return errDeliveryInvalidGo
	}
	if file == nil || len(file.Decls) == 0 {
		return errDeliveryGoNoDecls
	}
	return nil
}
