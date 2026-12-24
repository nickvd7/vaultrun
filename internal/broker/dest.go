// Package broker checks where a credentialed call may go.
// The API holds the secret; the destination still has to be on the session allowlist.
package broker

import (
	"fmt"
	"net"
	"net/url"
	"strings"
)

// HostAllowed reports whether host is listed. An empty allowlist denies every host.
func HostAllowed(host string, allowed []string) bool {
	if host == "" || len(allowed) == 0 {
		return false
	}
	host = strings.ToLower(strings.TrimSpace(host))
	for _, a := range allowed {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			continue
		}
		if a == host {
			return true
		}
		if strings.HasPrefix(a, "*.") && strings.HasSuffix(host, a[1:]) {
			return true
		}
		if _, cidr, err := net.ParseCIDR(a); err == nil {
			if ip := net.ParseIP(host); ip != nil && cidr.Contains(ip) {
				return true
			}
		}
	}
	return false
}

// DestinationAllowed allows a host when the hostname, or one of its resolved
// addresses, is on the session allowlist. Link-local and metadata addresses
// are refused even when listed.
func DestinationAllowed(host string, allowed []string) error {
	host = strings.TrimSpace(host)
	if host == "" {
		return fmt.Errorf("destination host is empty")
	}
	if err := refuseMetadata(host); err != nil {
		return err
	}
	if HostAllowed(host, allowed) {
		return nil
	}
	addrs, err := net.LookupHost(host)
	if err != nil {
		return fmt.Errorf("host is not in allowed_hosts")
	}
	for _, addr := range addrs {
		if err := refuseMetadata(addr); err != nil {
			return err
		}
		if HostAllowed(addr, allowed) {
			return nil
		}
	}
	return fmt.Errorf("host is not in allowed_hosts")
}

func refuseMetadata(host string) error {
	ip := net.ParseIP(host)
	if ip == nil {
		return nil
	}
	if v4 := ip.To4(); v4 != nil {
		ip = v4
	}
	if ip.IsLinkLocalUnicast() || ip.IsLinkLocalMulticast() {
		return fmt.Errorf("destination is a link-local address")
	}
	return nil
}

// PostgresHost returns the host from a URL or keyword DSN. The password is not returned.
func PostgresHost(dsn string) (string, error) {
	dsn = strings.TrimSpace(dsn)
	if dsn == "" {
		return "", fmt.Errorf("postgres dsn is empty")
	}
	if strings.Contains(dsn, "://") {
		u, err := url.Parse(dsn)
		if err != nil || u.Hostname() == "" {
			return "", fmt.Errorf("postgres dsn has no host")
		}
		return u.Hostname(), nil
	}
	for _, part := range strings.Fields(dsn) {
		key, val, ok := strings.Cut(part, "=")
		if ok && strings.EqualFold(key, "host") && val != "" {
			return val, nil
		}
	}
	return "", fmt.Errorf("postgres dsn has no host")
}

// MongoHost returns the single host from a MongoDB URI.
func MongoHost(uri string) (string, error) {
	uri = strings.TrimSpace(uri)
	u, err := url.Parse(uri)
	if err != nil || u.Hostname() == "" {
		return "", fmt.Errorf("mongo uri has no host")
	}
	if strings.Contains(u.Host, ",") {
		return "", fmt.Errorf("mongo uri must name one host")
	}
	return u.Hostname(), nil
}

// S3Hosts returns the hosts an S3 call may use. endpoint is the operator
// override (BROKER_S3_ENDPOINT); callers cannot choose it.
func S3Hosts(bucket, region, endpoint string) ([]string, error) {
	bucket = strings.TrimSpace(bucket)
	if bucket == "" || strings.ContainsAny(bucket, "/:@") {
		return nil, fmt.Errorf("invalid bucket")
	}
	if endpoint != "" {
		u, err := url.Parse(endpoint)
		if err != nil || u.Hostname() == "" {
			return nil, fmt.Errorf("BROKER_S3_ENDPOINT has no host")
		}
		return []string{u.Hostname()}, nil
	}
	if region == "" {
		region = "us-east-1"
	}
	return []string{
		"s3." + region + ".amazonaws.com",
		bucket + ".s3." + region + ".amazonaws.com",
		bucket + ".s3.amazonaws.com",
	}, nil
}

// AnyHostAllowed reports whether at least one candidate host is allowed.
func AnyHostAllowed(hosts []string, allowed []string) error {
	var last error
	for _, host := range hosts {
		if err := DestinationAllowed(host, allowed); err == nil {
			return nil
		} else {
			last = err
		}
	}
	if last == nil {
		return fmt.Errorf("host is not in allowed_hosts")
	}
	return last
}
