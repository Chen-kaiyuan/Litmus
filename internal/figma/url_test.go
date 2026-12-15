package figma

import (
	"errors"
	"testing"
)

func TestParseDesignURL(t *testing.T) {
	got, err := ParseDesignURL("https://www.figma.com/design/abc123/My-File?node-id=12-34")
	if err != nil {
		t.Fatal(err)
	}
	if got.FileKey != "abc123" || got.NodeID != "12:34" {
		t.Fatalf("got=%+v", got)
	}
	if got.URL != "https://www.figma.com/design/abc123/My-File?node-id=12-34" {
		t.Fatalf("URL was not preserved: %+v", got)
	}
	if _, err := ParseDesignURL("https://www.figma.com/design/abc123/My-File"); err == nil {
		t.Fatal("missing node-id must fail")
	}
}

func TestParseDesignURLAcceptsFigmaHostsAndColonNodeID(t *testing.T) {
	tests := []struct {
		name   string
		rawURL string
		key    string
		node   string
	}{
		{
			name:   "bare host and escaped colon",
			rawURL: "https://figma.com/design/FileKey987/Component?node-id=0%3A1",
			key:    "FileKey987",
			node:   "0:1",
		},
		{
			name:   "www host and literal colon",
			rawURL: "https://www.figma.com/design/AbC123/Frame?node-id=123:456",
			key:    "AbC123",
			node:   "123:456",
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseDesignURL(tt.rawURL)
			if err != nil {
				t.Fatal(err)
			}
			if got.FileKey != tt.key || got.NodeID != tt.node || got.URL != tt.rawURL {
				t.Fatalf("got=%+v", got)
			}
		})
	}
}

func TestParseDesignURLRejectsInvalidURLs(t *testing.T) {
	tests := []struct {
		name   string
		rawURL string
	}{
		{name: "empty", rawURL: ""},
		{name: "not a URL", rawURL: "figma.design"},
		{name: "http", rawURL: "http://www.figma.com/design/abc123/File?node-id=1-2"},
		{name: "wrong host", rawURL: "https://example.com/design/abc123/File?node-id=1-2"},
		{name: "host suffix attack", rawURL: "https://www.figma.com.example.com/design/abc123/File?node-id=1-2"},
		{name: "userinfo attack", rawURL: "https://www.figma.com@example.com/design/abc123/File?node-id=1-2"},
		{name: "wrong resource", rawURL: "https://www.figma.com/board/abc123/File?node-id=1-2"},
		{name: "missing file key", rawURL: "https://www.figma.com/design/?node-id=1-2"},
		{name: "empty file key segment", rawURL: "https://www.figma.com/design//File?node-id=1-2"},
		{name: "invalid file key", rawURL: "https://www.figma.com/design/abc-123/File?node-id=1-2"},
		{name: "missing node id", rawURL: "https://www.figma.com/design/abc123/File"},
		{name: "empty node id", rawURL: "https://www.figma.com/design/abc123/File?node-id="},
		{name: "non numeric node id", rawURL: "https://www.figma.com/design/abc123/File?node-id=abc-def"},
		{name: "single number node id", rawURL: "https://www.figma.com/design/abc123/File?node-id=123"},
		{name: "too many node id parts", rawURL: "https://www.figma.com/design/abc123/File?node-id=1-2-3"},
		{name: "empty node id part", rawURL: "https://www.figma.com/design/abc123/File?node-id=1--2"},
		{name: "negative node id", rawURL: "https://www.figma.com/design/abc123/File?node-id=-1-2"},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got, err := ParseDesignURL(tt.rawURL)
			if err == nil {
				t.Fatalf("expected failure, got %+v", got)
			}
			if !errors.Is(err, ErrInvalidDesign) {
				t.Fatalf("error=%v, want ErrInvalidDesign", err)
			}
		})
	}
}
