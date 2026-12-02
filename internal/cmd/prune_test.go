package cmd

import (
	"testing"
	"time"
)

func TestParseOlderThan(t *testing.T) {
	tests := []struct {
		input   string
		want    time.Duration
		wantErr bool
	}{
		{input: "", want: 0},
		{input: "0", want: 0},
		{input: "12h", want: 12 * time.Hour},
		{input: "30d", want: 30 * 24 * time.Hour},
		{input: "2w", want: 14 * 24 * time.Hour},
		{input: "1.5d", want: 36 * time.Hour},
		{input: "nope", wantErr: true},
		{input: "-3d", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.input, func(t *testing.T) {
			got, err := parseOlderThan(tt.input)
			if (err != nil) != tt.wantErr {
				t.Fatalf("parseOlderThan(%q) error = %v, wantErr %v", tt.input, err, tt.wantErr)
			}
			if !tt.wantErr && got != tt.want {
				t.Errorf("parseOlderThan(%q) = %v, want %v", tt.input, got, tt.want)
			}
		})
	}
}
