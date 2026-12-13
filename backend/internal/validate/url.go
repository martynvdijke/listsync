// Package validate ports the input checks the Python backend applies before it
// stores a setting or fetches a caller-supplied URL.
//
// The sources are list_sync/utils/url_safety.py,
// list_sync/utils/settings_validation.py and list_sync/utils/timezone_utils.py.
// Rejection messages are part of the API contract - the Python service returns
// them to users - so they are copied verbatim rather than paraphrased.
package validate

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// Addresses that hand out cloud credentials. Never a legitimate target, so
// these are refused even when a sink otherwise permits private addresses.
// Mirrors _METADATA_ADDRESSES in url_safety.py.
var metadataAddresses = map[string]struct{}{
	"169.254.169.254": {}, // AWS IMDS, Azure IMDS, DigitalOcean, Oracle
	"169.254.170.2":   {}, // AWS ECS task metadata
	"100.100.100.200": {}, // Alibaba Cloud
	"192.0.0.192":     {}, // Oracle Cloud legacy
	"fd00:ec2::254":   {}, // AWS IMDS over IPv6
}

// Mirrors _METADATA_HOSTNAMES: an exact match, not a suffix match, so
// "evil.metadata.goog" is not caught here (same as Python).
var metadataHostnames = map[string]struct{}{
	"metadata.google.internal": {},
	"metadata.goog":            {},
	"instance-data":            {},
}

// Ranges Python's ipaddress treats as is_private / is_loopback / is_link_local
// / is_reserved / is_multicast / is_unspecified. Go's IsPrivate, IsLoopback and
// IsLinkLocalUnicast cover a narrower set, so the ranges are listed explicitly.
//
// 100.64.0.0/10 is deliberately absent: Python does not classify the
// carrier-grade NAT range as private, so neither do we.
var privateIPv4Nets = mustCIDRs(
	"0.0.0.0/8",       // unspecified / "this network"
	"10.0.0.0/8",      // RFC 1918
	"127.0.0.0/8",     // loopback
	"169.254.0.0/16",  // link-local
	"172.16.0.0/12",   // RFC 1918
	"192.0.0.0/24",    // IETF protocol assignments
	"192.0.0.170/31",  // NAT64/DNS64 discovery
	"192.0.2.0/24",    // TEST-NET-1
	"192.168.0.0/16",  // RFC 1918
	"198.18.0.0/15",   // benchmarking
	"198.51.100.0/24", // TEST-NET-2
	"203.0.113.0/24",  // TEST-NET-3
	"224.0.0.0/4",     // multicast
	"240.0.0.0/4",     // reserved, incl. 255.255.255.255
)

// Python carves these two addresses back out of 192.0.0.0/24; they are the
// anycast addresses 6to4 and Teredo relays listen on.
var privateIPv4Exceptions = mustCIDRs(
	"192.0.0.9/32",
	"192.0.0.10/32",
)

var privateIPv6Nets = mustCIDRs(
	// is_private
	"::/128",         // unspecified
	"::1/128",        // loopback
	"::ffff:0:0/96",  // IPv4-mapped
	"64:ff9b:1::/48", // IPv4/IPv6 translation
	"100::/64",       // discard-only
	"2001::/23",      // IETF protocol assignments
	"2001:db8::/32",  // documentation
	"2002::/16",      // 6to4
	"3fff::/20",      // documentation (RFC 9637)
	"fc00::/7",       // unique local
	"fe80::/10",      // link-local
	// is_reserved
	"::/8",
	"100::/8",
	"200::/7",
	"400::/6",
	"800::/5",
	"1000::/4",
	"4000::/3",
	"6000::/3",
	"8000::/3",
	"a000::/3",
	"c000::/3",
	"e000::/4",
	"f000::/5",
	"f800::/6",
	"fe00::/9",
	// is_multicast
	"ff00::/8",
)

// Python carves these out of the private IPv6 ranges: globally reachable
// protocol assignments inside 2001::/23 (ORCHID, benchmarking).
var privateIPv6Exceptions = mustCIDRs(
	"2001:1::1/128",
	"2001:1::2/128",
	"2001:3::/32",
	"2001:4:112::/48",
	"2001:20::/28",
	"2001:30::/28",
)

func mustCIDRs(cidrs ...string) []*net.IPNet {
	nets := make([]*net.IPNet, 0, len(cidrs))
	for _, cidr := range cidrs {
		_, network, err := net.ParseCIDR(cidr)
		if err != nil {
			panic(fmt.Sprintf("validate: bad CIDR %q: %v", cidr, err))
		}
		nets = append(nets, network)
	}
	return nets
}

// CheckOutboundURL mirrors Python's validate_outbound_url: it returns nil when
// the URL is acceptable, or an error whose message is Python's rejection
// reason. allowPrivate=true is what the settings layer uses.
//
// The optional allowed_hosts allow-list of the Python function is not part of
// this API; no Go caller needs it.
func CheckOutboundURL(raw string, allowPrivate bool) error {
	if raw == "" {
		return errors.New("No URL supplied")
	}

	stripped := strings.TrimSpace(raw)

	parsed, err := url.Parse(stripped)
	if err != nil {
		return fmt.Errorf("Malformed URL (%s)", err)
	}

	// Python's urlparse lower-cases the scheme before it is inspected; Go's
	// url.Parse does too.
	if parsed.Scheme != "http" && parsed.Scheme != "https" {
		return fmt.Errorf("URL scheme '%s' is not allowed - only http and https are", parsed.Scheme)
	}

	// user:password@host can be used to disguise the real host from a reader,
	// and no legitimate caller here needs it.
	if parsed.User != nil {
		username := parsed.User.Username()
		password, _ := parsed.User.Password()
		if username != "" || password != "" {
			return errors.New("URLs with embedded credentials are not allowed")
		}
	}

	hostname := strings.TrimRight(strings.TrimSpace(parsed.Hostname()), ".")
	if hostname == "" {
		return errors.New("URL has no host")
	}

	lowered := strings.ToLower(hostname)

	if _, ok := metadataHostnames[lowered]; ok {
		return fmt.Errorf("'%s' is a cloud metadata endpoint", hostname)
	}

	// A literal address needs no lookup; a name needs every answer checked,
	// since one bad address among several is enough.
	var addresses []net.IP
	if ip := net.ParseIP(lowered); ip != nil {
		addresses = []net.IP{ip}
	} else {
		addresses, err = resolveHost(hostname)
		if err != nil {
			return err
		}
		if len(addresses) == 0 {
			return fmt.Errorf("'%s' resolved to no usable address", hostname)
		}
	}

	for _, address := range addresses {
		text := formatAddress(address, strings.Contains(lowered, ":"))
		if _, ok := metadataAddresses[text]; ok || isMetadataMappedAddress(address) {
			return fmt.Errorf("'%s' resolves to cloud metadata address %s", hostname, text)
		}

		if !allowPrivate && addressIsPrivate(address) {
			return fmt.Errorf("'%s' resolves to %s, which is on a private or reserved network", hostname, text)
		}
	}

	return nil
}

// resolveHost mirrors the Python resolver: every address the name answers with.
// The lookup uses the same name-resolution path as the Go default resolver
// (hosts file first, then DNS), like getaddrinfo.
func resolveHost(hostname string) ([]net.IP, error) {
	addresses, err := net.DefaultResolver.LookupIP(context.Background(), "ip", hostname)
	if err != nil {
		return nil, fmt.Errorf("could not resolve '%s' (%v)", hostname, err)
	}
	if len(addresses) == 0 {
		return nil, fmt.Errorf("'%s' resolved to no usable address", hostname)
	}
	return addresses, nil
}

// formatAddress renders an address the way Python's str() does. Go folds an
// IPv4-mapped IPv6 address to dotted-quad form, while Python keeps the
// "::ffff:" prefix when the address was written as IPv6 - so the original
// spelling of a literal decides how mapped addresses are shown.
func formatAddress(address net.IP, inputWasIPv6 bool) string {
	if inputWasIPv6 {
		if v4 := address.To4(); v4 != nil {
			return "::ffff:" + v4.String()
		}
	}
	return address.String()
}

// isMetadataMappedAddress reports whether an IPv4-mapped IPv6 address wraps a
// metadata IPv4 address, which Python also refuses.
func isMetadataMappedAddress(address net.IP) bool {
	if address.To4() == nil {
		return false
	}
	_, ok := metadataAddresses[address.To4().String()]
	return ok
}

// addressIsPrivate mirrors url_safety._address_is_private: an IPv4 address
// wrapped in IPv6 is unwrapped and tested as that IPv4 address.
func addressIsPrivate(address net.IP) bool {
	if v4 := address.To4(); v4 != nil {
		if containsIP(privateIPv4Exceptions, v4) {
			return false
		}
		return containsIP(privateIPv4Nets, v4)
	}
	if containsIP(privateIPv6Exceptions, address) {
		return false
	}
	return containsIP(privateIPv6Nets, address)
}

func containsIP(nets []*net.IPNet, address net.IP) bool {
	for _, network := range nets {
		if network.Contains(address) {
			return true
		}
	}
	return false
}
