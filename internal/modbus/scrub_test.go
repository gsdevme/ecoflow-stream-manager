package modbus

import (
	"errors"
	"net"
	"strings"
	"testing"
)

// TestScrub builds dial errors by hand, with no network, and checks that
// scrub leaves neither the device host nor any other network address in the
// text while keeping the original chain for errors.As.
func TestScrub(t *testing.T) {
	const host = "device.example"
	tests := []struct {
		name    string
		err     error
		host    string
		want    string
		absent  []string
		asCheck func(error) bool
	}{
		{
			name: "DNS failure names neither host nor DNS server",
			err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{
				Name: host, Server: "192.0.2.53:53", Err: "no such host", IsNotFound: true,
			}},
			host:   host,
			want:   "dial: lookup REDACTED: no such host",
			absent: []string{host, "192.0.2.53"},
			asCheck: func(err error) bool {
				var dns *net.DNSError
				return errors.As(err, &dns) && dns.IsNotFound
			},
		},
		{
			name: "DNS socket error names neither the DNS server nor the local address",
			err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{
				Name: host, Server: "192.0.2.53:53",
				Err: "read udp 192.0.2.10:41234->192.0.2.53:53: read: connection refused",
			}},
			host:   host,
			want:   "dial: lookup REDACTED: lookup failed",
			absent: []string{host, "192.0.2.53", "192.0.2.10"},
			asCheck: func(err error) bool {
				var dns *net.DNSError
				return errors.As(err, &dns)
			},
		},
		{
			name: "DNS timeout keeps its reason",
			err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.DNSError{
				Name: host, Server: "192.0.2.53:53",
				Err: "read udp 192.0.2.10:41234->192.0.2.53:53: i/o timeout", IsTimeout: true,
			}},
			host:   host,
			want:   "dial: lookup REDACTED: i/o timeout",
			absent: []string{host, "192.0.2.53", "192.0.2.10"},
			asCheck: func(err error) bool {
				var dns *net.DNSError
				return errors.As(err, &dns) && dns.Timeout()
			},
		},
		{
			name: "address error has the host replaced",
			err: &net.OpError{Op: "dial", Net: "tcp", Err: &net.AddrError{
				Err: "missing port in address", Addr: "192.0.2.1",
			}},
			host:   "192.0.2.1",
			want:   "dial: address REDACTED: missing port in address",
			absent: []string{"192.0.2.1"},
			asCheck: func(err error) bool {
				var addr *net.AddrError
				return errors.As(err, &addr)
			},
		},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := scrub(tt.err, tt.host)
			if got.Error() != tt.want {
				t.Errorf("scrub text = %q, want %q", got.Error(), tt.want)
			}
			for _, s := range tt.absent {
				if strings.Contains(got.Error(), s) {
					t.Errorf("scrub text %q contains %q", got.Error(), s)
				}
			}
			if !tt.asCheck(got) {
				t.Errorf("scrub lost the original error chain: %#v", got)
			}
		})
	}
}
