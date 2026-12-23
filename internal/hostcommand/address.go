package hostcommand

import (
	"context"
	"net"
	"strings"
	"time"

	"github.com/jackc/pgx/v5"
)

func reportedHostAddress(environment map[string]any) (string, error) {
	if environment == nil {
		return "", nil
	}
	raw, exists := environment["address"]
	if !exists || raw == nil {
		return "", nil
	}
	value, ok := raw.(string)
	if !ok {
		return "", ErrInvalidArgument
	}
	address := canonicalHostAddress(value)
	if address == "" {
		return "", ErrInvalidArgument
	}
	return address, nil
}

func inferHostAddressFromDevices(devices []DiscoveredDevice) string {
	found := ""
	for _, device := range devices {
		candidate := hostAddressFromEndpoint(device.Serial)
		if candidate == "" {
			if endpoint, ok := device.Connection["adb_endpoint"].(string); ok {
				candidate = hostAddressFromEndpoint(endpoint)
			}
		}
		if candidate == "" {
			continue
		}
		if found == "" {
			found = candidate
			continue
		}
		if found != candidate {
			return ""
		}
	}
	return found
}

func canonicalHostAddress(value string) string {
	value = strings.TrimSpace(value)
	if value == "" {
		return ""
	}
	ip := net.ParseIP(value)
	if ip == nil {
		return ""
	}
	return ip.String()
}

func hostAddressFromEndpoint(value string) string {
	value = strings.TrimSpace(value)
	if value == "" || strings.HasPrefix(value, "pending-") {
		return ""
	}
	if address := canonicalHostAddress(value); address != "" {
		return address
	}
	host, _, err := net.SplitHostPort(value)
	if err != nil {
		if strings.HasPrefix(value, "http://") || strings.HasPrefix(value, "https://") {
			trimmed := strings.TrimPrefix(strings.TrimPrefix(value, "https://"), "http://")
			host, _, err = net.SplitHostPort(trimmed)
			if err != nil {
				return canonicalHostAddress(trimmed)
			}
		} else {
			return ""
		}
	}
	return canonicalHostAddress(host)
}

func rewriteHostNameForAddress(name, oldAddress, newAddress string) string {
	name = strings.TrimSpace(name)
	if name == "" || oldAddress == "" || newAddress == "" || oldAddress == newAddress {
		return name
	}
	if !strings.Contains(name, oldAddress) {
		return name
	}
	return strings.ReplaceAll(name, oldAddress, newAddress)
}

func conventionalPoolName(platform, address string) string {
	if address == "" {
		return ""
	}
	if platform == "ios" {
		return "iOS - " + address
	}
	return "android-" + address
}

func staleHostAddresses(currentAddress, currentName, reportedAddress string) []string {
	seen := map[string]bool{}
	var stale []string
	add := func(value string) {
		value = canonicalHostAddress(value)
		if value == "" || value == reportedAddress || seen[value] {
			return
		}
		seen[value] = true
		stale = append(stale, value)
	}
	add(currentAddress)
	if index := strings.LastIndex(currentName, " - "); index >= 0 {
		add(currentName[index+3:])
	}
	return stale
}

func syncHostAddress(ctx context.Context, tx pgx.Tx, hostID, reportedAddress string, now time.Time) error {
	reportedAddress = canonicalHostAddress(reportedAddress)
	if reportedAddress == "" {
		return nil
	}
	var currentName, currentAddress string
	if err := tx.QueryRow(ctx, `SELECT name,COALESCE(address,'') FROM device_hosts WHERE id=$1 FOR UPDATE`, hostID).
		Scan(&currentName, &currentAddress); err != nil {
		return err
	}
	currentAddress = canonicalHostAddress(currentAddress)
	stale := staleHostAddresses(currentAddress, currentName, reportedAddress)
	if currentAddress == reportedAddress && len(stale) == 0 {
		return nil
	}
	var occupied bool
	if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_hosts WHERE address=$1 AND id<>$2)`, reportedAddress, hostID).Scan(&occupied); err != nil {
		return err
	}
	if occupied {
		return nil
	}
	nextName := currentName
	for _, oldAddress := range stale {
		nextName = rewriteHostNameForAddress(nextName, oldAddress, reportedAddress)
	}
	if nextName != currentName {
		if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_hosts WHERE name=$1 AND id<>$2)`, nextName, hostID).Scan(&occupied); err != nil {
			return err
		}
		if occupied {
			nextName = currentName
		}
	}
	if _, err := tx.Exec(ctx, `UPDATE device_hosts SET address=$2,name=$3,updated_at=$4 WHERE id=$1`,
		hostID, reportedAddress, nextName, now); err != nil {
		return err
	}
	for _, oldAddress := range stale {
		for _, platform := range []string{"android", "ios"} {
			oldPool := conventionalPoolName(platform, oldAddress)
			newPool := conventionalPoolName(platform, reportedAddress)
			if oldPool == "" || newPool == "" || oldPool == newPool {
				continue
			}
			if err := tx.QueryRow(ctx, `SELECT EXISTS(SELECT 1 FROM device_pools WHERE name=$1)`, newPool).Scan(&occupied); err != nil {
				return err
			}
			if occupied {
				continue
			}
			if _, err := tx.Exec(ctx, `UPDATE device_pools SET name=$2,updated_at=$3 WHERE name=$1`, oldPool, newPool, now); err != nil {
				return err
			}
		}
	}
	return nil
}
