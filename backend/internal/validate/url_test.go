package validate

import (
	"strings"
	"testing"
)

// These tests use only literal addresses and "localhost": no external DNS.
func TestCheckOutboundURL(t *testing.T) {
	tests := []struct {
		name         string
		raw          string
		allowPrivate bool
		wantErr      string // "" means the URL must be accepted
	}{
		{
			name:         "localhost with private allowed",
			raw:          "http://localhost:5055",
			allowPrivate: true,
		},
		{
			name:         "loopback literal with private allowed",
			raw:          "http://127.0.0.1:5055",
			allowPrivate: true,
		},
		{
			name:    "private literal is refused when private is not allowed",
			raw:     "http://10.1.2.3/",
			wantErr: "'10.1.2.3' resolves to 10.1.2.3, which is on a private or reserved network",
		},
		{
			name:         "private literal is accepted when private is allowed",
			raw:          "http://10.1.2.3/",
			allowPrivate: true,
		},
		{
			name:         "carrier-grade NAT is not private, as in Python",
			raw:          "http://100.64.0.1/",
			allowPrivate: false,
		},
		{
			name:    "reserved range is refused",
			raw:     "http://198.18.0.1/",
			wantErr: "'198.18.0.1' resolves to 198.18.0.1, which is on a private or reserved network",
		},
		{
			name:    "6to4 range is private",
			raw:     "http://[2002::1]/",
			wantErr: "'2002::1' resolves to 2002::1, which is on a private or reserved network",
		},
		{
			name:    "IPv6 reserved range is refused",
			raw:     "http://[6000::1]/",
			wantErr: "'6000::1' resolves to 6000::1, which is on a private or reserved network",
		},
		{
			name: "192.0.0.9 is carved out of 192.0.0.0/24",
			raw:  "http://192.0.0.9/",
		},
		{
			name: "a carved-out IPv6 assignment is allowed",
			raw:  "http://[2001:1::1]/",
		},
		{
			name:    "wrong scheme",
			raw:     "ftp://example.com/",
			wantErr: "URL scheme 'ftp' is not allowed - only http and https are",
		},
		{
			name:    "embedded credentials",
			raw:     "http://user:pass@127.0.0.1/",
			wantErr: "URLs with embedded credentials are not allowed",
		},
		{
			name:         "metadata IPv4 address",
			raw:          "http://169.254.169.254/",
			allowPrivate: true,
			wantErr:      "'169.254.169.254' resolves to cloud metadata address 169.254.169.254",
		},
		{
			name:         "metadata IPv4-mapped IPv6 address",
			raw:          "http://[::ffff:169.254.169.254]/",
			allowPrivate: true,
			wantErr:      "'::ffff:169.254.169.254' resolves to cloud metadata address ::ffff:169.254.169.254",
		},
		{
			name:         "metadata IPv6 address",
			raw:          "http://[fd00:ec2::254]/",
			allowPrivate: true,
			wantErr:      "'fd00:ec2::254' resolves to cloud metadata address fd00:ec2::254",
		},
		{
			name:    "metadata hostname",
			raw:     "http://metadata.google.internal/",
			wantErr: "'metadata.google.internal' is a cloud metadata endpoint",
		},
		{
			name:    "hostname-less URL",
			raw:     "http://",
			wantErr: "URL has no host",
		},
		{
			name:    "hostname-less URL with path",
			raw:     "http:///path",
			wantErr: "URL has no host",
		},
		{
			name:    "empty string",
			raw:     "",
			wantErr: "No URL supplied",
		},
		{
			name:    "whitespace-only string",
			raw:     "   ",
			wantErr: "URL scheme '' is not allowed - only http and https are",
		},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			err := CheckOutboundURL(test.raw, test.allowPrivate)
			if test.wantErr == "" {
				if err != nil {
					t.Fatalf("CheckOutboundURL(%q, %v) = %v, want nil", test.raw, test.allowPrivate, err)
				}
				return
			}
			if err == nil {
				t.Fatalf("CheckOutboundURL(%q, %v) = nil, want %q", test.raw, test.allowPrivate, test.wantErr)
			}
			if err.Error() != test.wantErr {
				t.Fatalf("CheckOutboundURL(%q, %v) = %q, want %q", test.raw, test.allowPrivate, err.Error(), test.wantErr)
			}
		})
	}
}

func TestCheckOutboundURLLocalhostNeedsPrivatePermission(t *testing.T) {
	err := CheckOutboundURL("http://localhost:5055", false)
	if err == nil {
		t.Fatal("CheckOutboundURL localhost without allowPrivate = nil, want a private-network rejection")
	}
	if !strings.Contains(err.Error(), "which is on a private or reserved network") {
		t.Fatalf("unexpected message: %q", err.Error())
	}
}
