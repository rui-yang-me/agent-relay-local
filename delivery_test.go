package main

import (
	"strings"
	"testing"
)

func TestValidateDelivery(t *testing.T) {
	cases := []struct {
		name    string
		format  string
		text    string
		wantErr bool
	}{
		{name: "legacy text", format: "", text: "hello", wantErr: false},
		{name: "blank format", format: " \t\n ", text: `{"ok":true}`, wantErr: true},
		{name: "empty text", format: "json", text: "", wantErr: true},
		{name: "blank text", format: "json", text: " \r\n\t ", wantErr: true},
		{name: "unknown format", format: "yaml", text: "a: 1", wantErr: true},
		{name: "valid json object", format: "json", text: `{"ok":true,"nested":{"empty":[],"obj":{}},"emoji":"\uD83D\uDE00"}`, wantErr: false},
		{name: "valid json array", format: "json", text: `[{"a":1},{"a":2}]`, wantErr: false},
		{name: "json empty object", format: "json", text: `{}`, wantErr: true},
		{name: "json empty array", format: "json", text: `[]`, wantErr: true},
		{name: "json top-level primitive", format: "json", text: `"hello"`, wantErr: true},
		{name: "json invalid syntax", format: "json", text: `{"a":}`, wantErr: true},
		{name: "json invalid utf8", format: "json", text: "{\"a\":\"\xff\"}", wantErr: true},
		{name: "json unpaired surrogate", format: "json", text: `{"a":"\uD800"}`, wantErr: true},
		{name: "json duplicate key", format: "json", text: `{"a":1,"a":2}`, wantErr: true},
		{name: "json duplicate escaped key", format: "json", text: `{"a":1,"\u0061":2}`, wantErr: true},
		{name: "json nested duplicate key", format: "json", text: `[{"x":{"k":1,"k":2}}]`, wantErr: true},
		{name: "json trailing value", format: "json", text: `{"a":1}{"b":2}`, wantErr: true},
		{name: "json trailing garbage", format: "json", text: `{"a":1} extra`, wantErr: true},
		{name: "valid go func", format: "go", text: "package sample\n\nfunc Answer() int { return 42 }\n", wantErr: false},
		{name: "valid go type", format: "go", text: "package sample\n\ntype Item struct{ ID int }\n", wantErr: false},
		{name: "go package only", format: "go", text: "package sample\n// comment only\n", wantErr: true},
		{name: "go missing package", format: "go", text: "func Answer() int { return 42 }\n", wantErr: true},
		{name: "go syntax error", format: "go", text: "package sample\nfunc broken( {\n", wantErr: true},
		{name: "go invalid utf8", format: "go", text: "package sample\n// \xff\nfunc f() {}\n", wantErr: true},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDelivery(tc.format, tc.text)
			if (err != nil) != tc.wantErr {
				t.Fatalf("validateDelivery(%q, ...) error = %v, wantErr %v", tc.format, err, tc.wantErr)
			}
		})
	}
}

func TestValidateDeliveryErrorNoLeak(t *testing.T) {
	const secret = "SECRET_MARKER_98765"
	cases := []struct {
		name   string
		format string
		text   string
	}{
		{name: "unknown format", format: secret, text: `{"a":1}`},
		{name: "json syntax", format: "json", text: `{"` + secret + `":`},
		{name: "json dup key", format: "json", text: `{"` + secret + `":1,"` + secret + `":2}`},
		{name: "json trailing", format: "json", text: `{"a":1} ` + secret},
		{name: "json invalid utf8", format: "json", text: "{\"k\":\"" + secret + "\xff\"}"},
		{name: "go syntax", format: "go", text: "package p\nfunc " + secret + "( {\n"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			err := validateDelivery(tc.format, tc.text)
			if err == nil {
				t.Fatalf("expected error for %s", tc.name)
			}
			msg := err.Error()
			if msg == "" {
				t.Fatalf("expected non-empty error message for %s", tc.name)
			}
			if strings.Contains(msg, secret) {
				t.Fatalf("error message leaked input content: %q", msg)
			}
		})
	}
}
