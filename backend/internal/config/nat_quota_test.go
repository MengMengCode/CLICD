package config

import (
	"errors"
	"path/filepath"
	"reflect"
	"testing"
)

func TestSetContainerIPv4NATQuota(t *testing.T) {
	dir := t.TempDir()
	resetConfigStoreForTest(t)
	t.Cleanup(func() { resetConfigStoreForTest(t) })
	SetConfigPath(filepath.Join(dir, "config.json"))
	if err := openConfigDB(); err != nil {
		t.Fatal(err)
	}
	independent := false
	ipv4 := []PortMapping{{HostPort: 30022, ContainerPort: 22, Protocol: "tcp"}, {HostPort: 30080, ContainerPort: 80, Protocol: "tcp"}}
	ipv6 := []PortMapping{{HostPort: 30122, ContainerPort: 22, Protocol: "tcp"}, {HostPort: 30180, ContainerPort: 80, Protocol: "tcp"}, {HostPort: 30443, ContainerPort: 443, Protocol: "tcp"}}
	AppConfig = &ClicdConfig{Containers: []Container{
		{ID: 1, UUID: "nat4", Name: "shared-quota", PortMappingLimit: 3, PortMappings: ipv4, IPv6NATSyncIPv4: &independent, IPv6PortMappings: ipv6},
		{ID: 2, UUID: "no-nat4", Name: "no-nat4"},
		{ID: 3, UUID: "dual", Name: "separate-quotas", PortMappingLimit: 3, PortMappings: ipv4, IPv6NATSyncIPv4: &independent, IPv6PortMappings: ipv6, IPv6PortMappingLimit: 3},
	}}
	if err := SaveConfig(); err != nil {
		t.Fatal(err)
	}

	for _, tc := range []struct{ id, limit int }{{1, 0}, {1, 65}, {2, 4}, {1, 1}, {1, 2}} {
		if err := SetContainerIPv4NATQuota(tc.id, tc.limit); !errors.Is(err, ErrInvalidIPv4NATQuota) {
			t.Errorf("set quota %d for %d = %v, want quota validation error", tc.limit, tc.id, err)
		}
	}
	if got := FindContainer(1).PortMappingLimit; got != 3 {
		t.Fatalf("invalid edit changed quota to %d", got)
	}
	if err := SetContainerIPv4NATQuota(3, 2); err != nil {
		t.Fatalf("lowering an independently configured IPv4 quota: %v", err)
	}
	if err := SetContainerIPv4NATQuota(1, 4); err != nil {
		t.Fatalf("raise inherited quota: %v", err)
	}
	c := FindContainer(1)
	if c.PortMappingLimit != 4 || !reflect.DeepEqual(c.PortMappings, ipv4) || !reflect.DeepEqual(c.IPv6PortMappings, ipv6) {
		t.Fatalf("edit changed mappings or failed to raise quota: %+v", c)
	}

	if _, err := db.Exec(`CREATE TRIGGER fail_quota_update BEFORE UPDATE OF port_mapping_limit ON containers
		BEGIN SELECT RAISE(ABORT, 'simulated quota save failure'); END`); err != nil {
		t.Fatal(err)
	}
	if err := SetContainerIPv4NATQuota(1, 5); err == nil {
		t.Fatal("database failure did not reject the update")
	}
	if c.PortMappingLimit != 4 {
		t.Fatalf("failed edit changed in-memory quota: got %d", c.PortMappingLimit)
	}
	var storedLimit int
	if err := db.QueryRow("SELECT port_mapping_limit FROM containers WHERE id = ?", c.ID).Scan(&storedLimit); err != nil || storedLimit != 4 {
		t.Fatalf("persisted quota = %d, error %v, want 4", storedLimit, err)
	}
}
