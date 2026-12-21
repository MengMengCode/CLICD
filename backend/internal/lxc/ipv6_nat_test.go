package lxc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"clicd/internal/config"
)

const nat6TestHost = `[{"ifname":"lxcbr0","addr_info":[]},{"ifname":"uplink0","addr_info":[{"local":"2606:4700:abcd::10","prefixlen":128}]}]`

func setupIPv6NATTest(t *testing.T) (*Manager, *[]string) {
	t.Helper()
	previous, command, save := config.AppConfig, runIPv6NATCommand, saveIPv6NATConfig
	applyPorts, cleanPorts, firewall, running := applyIPv6NATPorts, cleanIPv6NATPorts, applyIPv6NATFirewall, ipv6NATGuestRunning
	portCommand, endpoint := runIPv6PortMappingCommand, nat6PortEndpoint
	t.Cleanup(func() {
		config.AppConfig, runIPv6NATCommand, saveIPv6NATConfig = previous, command, save
		applyIPv6NATPorts, cleanIPv6NATPorts, applyIPv6NATFirewall, ipv6NATGuestRunning = applyPorts, cleanPorts, firewall, running
		runIPv6PortMappingCommand, nat6PortEndpoint = portCommand, endpoint
	})
	config.AppConfig = &config.ClicdConfig{IPv6NAT: config.IPv6NATSettings{Subnet: config.DefaultIPv6NATSubnet, Interface: "uplink0"}}
	var calls []string
	runIPv6NATCommand = func(name string, args ...string) ([]byte, error) {
		call := name + " " + strings.Join(args, " ")
		calls = append(calls, call)
		switch {
		case call == "ip -j -6 address show":
			return []byte(nat6TestHost), nil
		case call == "ip -j -6 route show":
			return []byte(`[]`), nil
		case strings.HasPrefix(call, "sysctl -n "):
			return []byte("0\n"), nil
		case strings.Contains(call, " -C "):
			return nil, errors.New("rule not found")
		default:
			return nil, nil
		}
	}
	saveIPv6NATConfig = func() error { return nil }
	applyIPv6NATPorts = func(*Manager, int) error { return nil }
	cleanIPv6NATPorts = func(*Manager, int) error { return nil }
	applyIPv6NATFirewall = func(int) error { return nil }
	ipv6NATGuestRunning = func(*Manager, *config.Container) bool { return false }
	runIPv6PortMappingCommand = func(string, ...string) ([]byte, error) { return nil, nil }
	nat6PortEndpoint = NAT6Endpoint
	return &Manager{LxcPath: t.TempDir()}, &calls
}

func TestIPv6NATUsesHost128WithoutAllocatingFromIt(t *testing.T) {
	_, _ = setupIPv6NATTest(t)
	config.AppConfig.IPv6NAT.Enabled = true
	status := GetIPv6NATStatus()
	if !status.Available || status.HostAddress != "2606:4700:abcd::10" || status.Interface != "uplink0" {
		t.Fatalf("/128 uplink rejected: %+v", status)
	}
	c := &config.Container{ID: 1}
	if err := prepareIPv6NATAddress(c); err != nil {
		t.Fatal(err)
	}
	guest, host, _, enabled := NAT6Endpoint(c)
	if !enabled || guest != "fd42:636c:6963::1001" || host != status.HostAddress {
		t.Fatalf("wrong NAT6 endpoint: guest=%s host=%s enabled=%v", guest, host, enabled)
	}
	for _, c := range []*config.Container{{ID: 2, Virtualization: config.VirtualizationKVM}, {ID: 3, LANIPv4Mode: config.LANIPv4ModeDHCP}} {
		if err := prepareIPv6NATAddress(c); err != nil || c.IPv6NATAddress != "" {
			t.Fatalf("unmanaged network was modified: %+v %v", c, err)
		}
	}
}

func TestSharedIPv6DefaultOnlyWithoutDedicatedAddress(t *testing.T) {
	m, _ := setupIPv6NATTest(t)
	addNAT6Fixture(t, m, config.Container{ID: 1})
	addNAT6Fixture(t, m, config.Container{ID: 2, IPv6: "3fff:83::2", IPv6Interface: "uplink0"})
	addNAT6Fixture(t, m, config.Container{ID: 3, IPv6Addresses: []config.IPv6Assignment{{Address: "3fff:83::3"}}})
	settings := currentIPv6NATSettings()
	settings.Enabled = true
	if _, err := m.ConfigureIPv6NAT(settings); err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		id   int
		want string
	}{{1, "fd42:636c:6963::1001"}, {2, ""}, {3, ""}} {
		c := config.FindContainer(tc.id)
		if c.IPv6NATAddress != tc.want {
			t.Fatalf("enabling NAT6 assigned guest %d %q, want %q", tc.id, c.IPv6NATAddress, tc.want)
		}
		if err := prepareIPv6NATAddress(c); err != nil || c.IPv6NATAddress != tc.want {
			t.Fatalf("start changed address for guest %d: %q, %v", tc.id, c.IPv6NATAddress, err)
		}
	}
	// Adding a dedicated address later must not break existing ULA forwards.
	mixed := config.FindContainer(1)
	mixed.IPv6 = "3fff:83::1"
	guest, _, _, active := NAT6Endpoint(mixed)
	if !active || guest != "fd42:636c:6963::1001" {
		t.Fatalf("mixed guest lost its shared endpoint: %q", guest)
	}
}

func TestRestoreSharedIPv6AfterClearingPublic(t *testing.T) {
	for _, scenario := range []string{"success", "disabled", "port conflict", "save failed", "network failed"} {
		t.Run(scenario, func(t *testing.T) {
			m, calls := setupIPv6NATTest(t)
			config.AppConfig.IPv6NAT.Enabled = scenario != "disabled"
			c := config.Container{ID: 1, Name: "public", IPv6: "3fff:83::1", IPv6Interface: "uplink0",
				PortMappings: []config.PortMapping{{HostPort: 31080, ContainerPort: 80, Protocol: "tcp"}}}
			c.NormalizeNetworkAssignments()
			addNAT6Fixture(t, m, c)
			if scenario == "port conflict" {
				addNAT6Fixture(t, m, config.Container{ID: 2, Name: "shared", IPv6NATAddress: "fd42:636c:6963::1002", PortMappings: c.PortMappings})
			}
			if scenario == "save failed" {
				saveIPv6NATConfig = func() error { return errors.New("save failed") }
			}
			if scenario == "network failed" {
				applyIPv6NATPorts = func(*Manager, int) error { return errors.New("apply failed") }
			}
			live := config.FindContainer(1)
			file := filepath.Join(m.LxcPath, c.LxcName(), "config")
			before, _ := os.ReadFile(file)
			restored, err := m.restoreSharedIPv6(live)
			after, _ := os.ReadFile(file)
			if scenario == "success" {
				if err != nil || !restored || live.IPv6 != "" || len(live.IPv6Addresses) != 0 ||
					live.IPv6NATAddress != "fd42:636c:6963::1001" || !strings.Contains(string(after), live.IPv6NATAddress+"/128") {
					t.Fatalf("failed to restore shared address: %v, config %s", err, after)
				}
				return
			}
			if restored || (err == nil) != (scenario == "disabled") || live.IPv6NATAddress != "" ||
				live.IPv6 != c.IPv6 || len(live.IPv6Addresses) != 1 || string(before) != string(after) {
				t.Fatalf("public address did not survive %s: restored=%v, error=%v", scenario, restored, err)
			}
			if scenario == "port conflict" && len(*calls) > 0 {
				t.Fatal("changed networking before port validation")
			}
		})
	}
}

func TestPublicIPv6CleansOnlyMatchingLegacyRulesOnRestart(t *testing.T) {
	setupIPv6PortMappingTest(t, false)
	clean, ports, command := restorePortMappingOrphans, restoreContainerPortMappings, runIPv6NATCommand
	t.Cleanup(func() {
		restorePortMappingOrphans, restoreContainerPortMappings, runIPv6NATCommand = clean, ports, command
	})
	restorePortMappingOrphans = func(*Manager) {}
	restoreContainerPortMappings = func(*Manager, int) error { return nil }
	config.AppConfig.Containers = []config.Container{
		{ID: 1, Status: "running", IP: "10.0.0.1", IPv6: "3fff:83::1", IPv6Interface: "wan0"},
		{ID: 2, Status: "running", IP: "10.0.0.2", IPv6: "3fff:83::2", IPv6Interface: "wan0", Virtualization: config.VirtualizationKVM},
		{ID: 3, Status: "running", IP: "10.0.0.3", IPv6Addresses: []config.IPv6Assignment{{Address: "3fff:83::3", Interface: "wan1"}}},
	}
	rules := map[string]int{
		"ip6tables -w 5 -t nat -D POSTROUTING -s 3fff:83::1/128 -o wan0 -j MASQUERADE": 2,
		"ip6tables -w 5 -t nat -D POSTROUTING -s 3fff:83::3/128 -o wan1 -j MASQUERADE": 1,
	}
	runIPv6NATCommand = func(name string, args ...string) ([]byte, error) {
		key := name + " " + strings.Join(args, " ")
		if _, ok := rules[key]; !ok {
			t.Fatalf("unexpected operation: %s", key)
		}
		if rules[key] == 0 {
			return nil, errors.New("Bad rule (does a matching rule exist in that chain?)")
		}
		rules[key]--
		return nil, nil
	}
	EnsureAllRunningPortMappings()
	for rule, count := range rules {
		if count != 0 {
			t.Fatalf("legacy rule still active: %s", rule)
		}
	}
}

func TestIPv6NATRejectsOverlappingHostNetworks(t *testing.T) {
	_, _ = setupIPv6NATTest(t)
	previous := runIPv6NATCommand
	for _, route := range []bool{false, true} {
		runIPv6NATCommand = func(name string, args ...string) ([]byte, error) {
			call := name + " " + strings.Join(args, " ")
			if route && call == "ip -j -6 route show" {
				return []byte(`[{"dst":"fd42:636c:6963::/64","dev":"other0"}]`), nil
			}
			if !route && call == "ip -j -6 address show" {
				return []byte(`[{"ifname":"other0","addr_info":[{"local":"fd42:636c:6963::2","prefixlen":64}]}]`), nil
			}
			return previous(name, args...)
		}
		if GetIPv6NATStatus().Available {
			t.Fatalf("overlapping network was accepted (route=%v)", route)
		}
	}
}

func TestIPv6NATCommandsPreserveRAAndRollback(t *testing.T) {
	_, calls := setupIPv6NATTest(t)
	settings := currentIPv6NATSettings()
	host, err := inspectIPv6NATHost(settings)
	if err != nil {
		t.Fatal(err)
	}
	change := &ipv6NATChange{}
	if err := setupIPv6NATHost(settings, host, change); err != nil {
		t.Fatal(err)
	}
	c := &config.Container{ID: 1, IPv6NATAddress: "fd42:636c:6963::1001"}
	if err := setupIPv6NATContainer(c, host, change); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*calls, "\n")
	ra, forwarding := strings.Index(all, "uplink0/accept_ra=2"), strings.Index(all, "all/forwarding=1")
	if ra < 0 || forwarding < ra || !strings.Contains(all, "--to-source 2606:4700:abcd::10") || strings.Contains(all, "proxy_ndp") || strings.Contains(all, "neigh") {
		t.Fatalf("unsafe NAT66 command plan:\n%s", all)
	}
	if err := change.rollback(); err != nil {
		t.Fatal(err)
	}
	all = strings.Join(*calls, "\n")
	if !strings.Contains(all, "-D POSTROUTING") || !strings.Contains(all, "route del fd42:636c:6963::1001/128") || !strings.Contains(all, "uplink0/accept_ra=0") {
		t.Fatalf("new network state was not reversed:\n%s", all)
	}
}

func addNAT6Fixture(t *testing.T, m *Manager, c config.Container) {
	t.Helper()
	dir := filepath.Join(m.LxcPath, c.LxcName())
	if err := os.MkdirAll(dir, 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(dir, "config"), []byte("lxc.net.0.type = veth\nlxc.net.0.link = lxcbr0\n"), 0644); err != nil {
		t.Fatal(err)
	}
	config.AppConfig.Containers = append(config.AppConfig.Containers, c)
}

func TestConfigureIPv6NATPreflightsPortsBeforeNetworkChanges(t *testing.T) {
	m, calls := setupIPv6NATTest(t)
	for id := 1; id <= 2; id++ {
		addNAT6Fixture(t, m, config.Container{ID: id, Name: "guest", PortMappingLimit: 1, PortMappings: []config.PortMapping{{HostPort: 30080, ContainerPort: 80 + id, Protocol: "tcp"}}})
	}
	settings := currentIPv6NATSettings()
	settings.Enabled = true
	if _, err := m.ConfigureIPv6NAT(settings); err == nil {
		t.Fatal("conflicting IPv4 mappings were mirrored onto one IPv6 port")
	}
	for _, call := range *calls {
		if !strings.HasPrefix(call, "ip -j -6 ") {
			t.Fatalf("preflight failure modified host state: %s", call)
		}
	}
	if config.AppConfig.IPv6NAT.Enabled || config.AppConfig.Containers[0].IPv6NATAddress != "" {
		t.Fatal("preflight failure changed persistent candidate state")
	}
}

func TestConfigureIPv6NATRollsBackPersistenceFailure(t *testing.T) {
	m, calls := setupIPv6NATTest(t)
	addNAT6Fixture(t, m, config.Container{ID: 1, Name: "guest"})
	path := filepath.Join(m.LxcPath, "ct-1", "config")
	before, _ := os.ReadFile(path)
	saveIPv6NATConfig = func() error { return errors.New("disk full") }
	settings := currentIPv6NATSettings()
	settings.Enabled = true
	if _, err := m.ConfigureIPv6NAT(settings); err == nil || !strings.Contains(err.Error(), "disk full") {
		t.Fatalf("persistence failure=%v", err)
	}
	after, _ := os.ReadFile(path)
	if string(before) != string(after) || config.AppConfig.IPv6NAT.Enabled || config.AppConfig.Containers[0].IPv6NATAddress != "" {
		t.Fatal("failed enable left changed configuration")
	}
	all := strings.Join(*calls, "\n")
	if !strings.Contains(all, "-D INPUT") || !strings.Contains(all, "address del fd42:636c:6963::1/64") {
		t.Fatalf("host setup was not rolled back:\n%s", all)
	}
}

func TestNAT6OnlyQuotaDoesNotEnableIPv4NAT(t *testing.T) {
	no := false
	cfg := ContainerConfig{AssignNAT: &no, IPv6PortMappingCount: 4, PortMappingCount: 3, ExtraPorts: []int{80}}
	if err := cfg.NormalizeCreateNATMappings(); err != nil {
		t.Fatal(err)
	}
	if cfg.WantsNAT() || cfg.PortMappingCount != 0 || cfg.IPv6PortMappingCount != 4 || len(cfg.NATPortMappings) != 0 {
		t.Fatalf("NAT6-only request enabled IPv4 egress: %+v", cfg)
	}
	for _, invalid := range []int{-1, 65} {
		cfg.IPv6PortMappingCount = invalid
		if err := cfg.NormalizeCreateNATMappings(); err == nil {
			t.Fatalf("accepted quota %d", invalid)
		}
	}
}

func TestConfigureIPv6NATDoesNotAdoptExistingBridgeULA(t *testing.T) {
	m, _ := setupIPv6NATTest(t)
	previous := runIPv6NATCommand
	runIPv6NATCommand = func(name string, args ...string) ([]byte, error) {
		if name+" "+strings.Join(args, " ") == "ip -j -6 address show" {
			return []byte(strings.Replace(nat6TestHost, `"addr_info":[]`, `"addr_info":[{"local":"fd42:636c:6963::1","prefixlen":64}]`, 1)), nil
		}
		return previous(name, args...)
	}
	settings := currentIPv6NATSettings()
	settings.Enabled = true
	if _, err := m.ConfigureIPv6NAT(settings); err == nil || !strings.Contains(err.Error(), "already in use") {
		t.Fatalf("existing bridge gateway was adopted: %v", err)
	}
}

func TestConfigureIPv6NATDisableRemovesOwnedNDPOnly(t *testing.T) {
	m, calls := setupIPv6NATTest(t)
	config.AppConfig.IPv6NAT.Enabled = true
	previous := runIPv6NATCommand
	runIPv6NATCommand = func(name string, args ...string) ([]byte, error) {
		if strings.Contains(strings.Join(args, " "), " -C INPUT ") {
			*calls = append(*calls, name+" "+strings.Join(args, " "))
			return nil, nil
		}
		return previous(name, args...)
	}
	settings := currentIPv6NATSettings()
	settings.Enabled = false
	if _, err := m.ConfigureIPv6NAT(settings); err != nil {
		t.Fatal(err)
	}
	all := strings.Join(*calls, "\n")
	for _, kind := range []string{"135", "136"} {
		if !strings.Contains(all, "-D INPUT -i lxcbr0 -p ipv6-icmp --icmpv6-type "+kind) {
			t.Fatalf("owned NDP rule %s remained: %s", kind, all)
		}
	}
	if strings.Contains(all, "sysctl -w") {
		t.Fatal("disable reset shared forwarding/RA settings")
	}
}

func TestStoppedDiskImageDefersInitChangesUntilMountedStartSync(t *testing.T) {
	m, _ := setupIPv6NATTest(t)
	addNAT6Fixture(t, m, config.Container{ID: 1, Name: "guest"})
	c := &config.AppConfig.Containers[0]
	rootfs := filepath.Join(m.LxcPath, c.LxcName(), "rootfs")
	script := filepath.Join(rootfs, "usr", "local", "sbin", "clicd-ipv6-init")
	if err := os.MkdirAll(filepath.Dir(script), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(script, []byte("old disk init"), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(filepath.Dir(rootfs), "rootfs.img"), nil, 0600); err != nil {
		t.Fatal(err)
	}
	previous := ipv6NATRootfsMounted
	t.Cleanup(func() { ipv6NATRootfsMounted = previous })
	mounted := false
	ipv6NATRootfsMounted = func(string, string) bool { return mounted }
	settings := currentIPv6NATSettings()
	settings.Enabled = true
	if _, err := m.ConfigureIPv6NAT(settings); err != nil {
		t.Fatal(err)
	}
	settings.Enabled = false
	if _, err := m.ConfigureIPv6NAT(settings); err != nil {
		t.Fatal(err)
	}
	if data, err := os.ReadFile(script); err != nil || string(data) != "old disk init" {
		t.Fatalf("unmounted image mountpoint was changed: %q %v", data, err)
	}
	// Start calls this synchronization after ensureDiskImageMounted. Stale init
	// inside the now mounted OS must be removed even when hasLXCIPv6 is false.
	mounted = true
	if err := m.syncLXCIPv6Config(c); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(script); !os.IsNotExist(err) {
		t.Fatalf("stale NAT6 init survived mounted startup: %v", err)
	}
}
