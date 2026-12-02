package sandbox

import "testing"

func TestPortMappingValidation(t *testing.T) {
	tests := []struct {
		name    string
		host    int
		sandbox int
		proto   string
		wantErr bool
	}{
		{name: "valid tcp4", host: 8080, sandbox: 3000, proto: "tcp4"},
		{name: "valid udp", host: 5353, sandbox: 53, proto: "udp"},
		{name: "default protocol", host: 8080, sandbox: 80, proto: ""},
		{name: "host out of range", host: 0, sandbox: 3000, proto: "tcp4", wantErr: true},
		{name: "sandbox out of range", host: 8080, sandbox: 70000, proto: "tcp4", wantErr: true},
		{name: "unknown protocol", host: 8080, sandbox: 3000, proto: "sctp", wantErr: true},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			err := ValidatePortMapping(tt.host, tt.sandbox, tt.proto)
			if (err != nil) != tt.wantErr {
				t.Fatalf("ValidatePortMapping() error = %v, wantErr %v", err, tt.wantErr)
			}
		})
	}
}

func TestNormalizePortProtocol(t *testing.T) {
	if got := NormalizePortProtocol(""); got != "tcp4" {
		t.Errorf("NormalizePortProtocol(\"\") = %q, want tcp4", got)
	}
	if got := NormalizePortProtocol(" UDP "); got != "udp" {
		t.Errorf("NormalizePortProtocol(\" UDP \") = %q, want udp", got)
	}
}
