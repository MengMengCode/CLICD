package config

import (
	"errors"
	"fmt"
)

var ErrInvalidIPv4NATQuota = errors.New("invalid IPv4 NAT port quota")

// SetContainerIPv4NATQuota changes the limit without changing the mappings.
// Callers serialize this with IPv4 and IPv6 port mapping changes.
func SetContainerIPv4NATQuota(id, limit int) error {
	if limit < 1 || limit > 64 {
		return fmt.Errorf("%w: must be between 1 and 64", ErrInvalidIPv4NATQuota)
	}
	allocationMu.Lock()
	defer allocationMu.Unlock()

	c := FindContainer(id)
	if c == nil || c.PortMappingLimit <= 0 {
		return fmt.Errorf("%w: container has no IPv4 NAT port quota", ErrInvalidIPv4NATQuota)
	}
	if limit < len(c.PortMappings) {
		return fmt.Errorf("%w: %d IPv4 mappings are already assigned", ErrInvalidIPv4NATQuota, len(c.PortMappings))
	}
	if c.IPv6PortMappingLimit <= 0 && c.IPv6NATSyncIPv4 != nil && !*c.IPv6NATSyncIPv4 && limit < len(c.IPv6PortMappings) {
		return fmt.Errorf("%w: %d independent IPv6 mappings share this quota", ErrInvalidIPv4NATQuota, len(c.IPv6PortMappings))
	}
	if limit == c.PortMappingLimit {
		return nil
	}

	dbMu.Lock()
	defer dbMu.Unlock()
	if db == nil {
		return fmt.Errorf("sqlite database is not initialized")
	}
	result, err := db.Exec("UPDATE containers SET port_mapping_limit = ? WHERE id = ?", limit, id)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return err
	}
	if rows != 1 {
		return fmt.Errorf("cannot update port quota for missing container %d", id)
	}
	c.PortMappingLimit = limit
	return nil
}
