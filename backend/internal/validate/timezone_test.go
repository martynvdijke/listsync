package validate

import (
	"strings"
	"testing"
)

func TestNormalizeTimezone(t *testing.T) {
	tests := []struct {
		name  string
		input string
		want  string // "" means an error is expected
	}{
		{name: "empty input", input: "", want: "UTC"},
		{
			// There is no lowercase "utc" zone in tzdata, so the source falls
			// through to the abbreviation table, which maps UTC to UTC. The
			// original case only survives when the string loads as a zone.
			name:  "lowercase utc via the abbreviation table",
			input: "utc",
			want:  "UTC",
		},
		{name: "IANA name unchanged", input: "Europe/Amsterdam", want: "Europe/Amsterdam"},
		{name: "positive hour offset", input: "UTC+1", want: "Etc/GMT-1"},
		{name: "negative hour offset", input: "UTC-5", want: "Etc/GMT+5"},
		{name: "GMT offset", input: "GMT+2", want: "Etc/GMT-2"},
		{name: "offset with minutes falls back to UTC", input: "UTC+5:30", want: "UTC"},
		{name: "offset beyond the range", input: "UTC+14:30", want: ""},
		{name: "offset with bad minutes", input: "UTC+1:10", want: ""},
		// "EST" is a legacy tzdata zone file as well as an abbreviation, and the
		// source checks for a loadable zone first. Verified against the Python
		// implementation, which returns "EST" here for the same reason. The
		// resolved table value is reachable through a lowercase spelling.
		{name: "EST loads as a legacy zone before the table is consulted", input: "EST", want: "EST"},
		{name: "ambiguous EST table value, lowercased", input: "est", want: "Australia/Sydney"},
		{name: "ambiguous IST resolves to the last definition", input: "IST", want: "Asia/Jerusalem"},
		{name: "ambiguous CST resolves to the last definition", input: "CST", want: "America/Mexico_City"},
		{name: "ambiguous PST resolves to the last definition", input: "PST", want: "America/Tijuana"},
		{name: "single-letter Z", input: "Z", want: "UTC"},
		{name: "CET loads as a legacy zone", input: "CET", want: "CET"},
		{name: "CET table value, lowercased", input: "cet", want: "Europe/Berlin"},
		// "Europe" is a directory, not a zone, and no variation of it loads.
		{name: "bare continent", input: "Europe", want: ""},
		{name: "whitespace only", input: "   ", want: ""},
		{name: "unknown name", input: "Not/AZone", want: ""},
		{name: "variant with underscore", input: "America/New_York", want: "America/New_York"},
		{name: "variant via dash replacement", input: "America-New_York", want: ""},
	}

	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := NormalizeTimezone(test.input)
			if test.want == "" {
				if err == nil {
					t.Fatalf("NormalizeTimezone(%q) = %q, nil; want an error", test.input, got)
				}
				return
			}
			if err != nil {
				t.Fatalf("NormalizeTimezone(%q) error = %v, want %q", test.input, err, test.want)
			}
			if got != test.want {
				t.Fatalf("NormalizeTimezone(%q) = %q, want %q", test.input, got, test.want)
			}
		})
	}
}

func TestNormalizeTimezoneErrorText(t *testing.T) {
	_, err := NormalizeTimezone("UTC+14:30")
	if err == nil {
		t.Fatal("expected an error for UTC+14:30")
	}
	want := "Invalid timezone offset: UTC+14:30. Offset must be between -14:00 and +14:00"
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}

	_, err = NormalizeTimezone("UTC+1:10")
	if err == nil {
		t.Fatal("expected an error for UTC+1:10")
	}
	want = "Invalid timezone offset: UTC+1:10. Minutes must be 00, 30, or 45"
	if err.Error() != want {
		t.Fatalf("message = %q, want %q", err.Error(), want)
	}

	_, err = NormalizeTimezone("Not/AZone")
	if err == nil {
		t.Fatal("expected an error for Not/AZone")
	}
	if !strings.HasPrefix(err.Error(), "Unknown timezone: 'Not/AZone'. Supported formats:") {
		t.Fatalf("message = %q, want the Unknown timezone prefix", err.Error())
	}
}
