package lxc

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/netip"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"clicd/internal/config"
)

const (
	lxcDHCPConfig    = "/etc/dnsmasq.d-available/clicd-lxc.conf"
	lxcDHCPHosts     = "/etc/dnsmasq.d-available/clicd-lxc.hosts"
	lxcDHCPDefaults  = "/etc/default/lxc-net"
	lxcDHCPDirective = "dhcp-hostsfile=" + lxcDHCPHosts
)

// Serialize changes to the hosts file, including the read used to plan a batch.
var lxcDHCPHostsMu sync.Mutex

type BatchNATIPv4Plan struct {
	Addresses []string `json:"addresses"`
	Start     string   `json:"start,omitempty"`
	Skipped   []string `json:"skipped,omitempty"`
}

type lxcDHCPServer struct {
	pid       string
	leaseFile string
	rangeIPv4 string
}

// PrepareNATIPv4Host upgrades the uncustomized lxc-net configuration used by
// previous CLICD installers. Only restart an active bridge when it has no guests.
func PrepareNATIPv4Host() error {
	if _, err := os.Stat(lxcDHCPDefaults + ".clicd-created"); err != nil {
		if _, err := os.Stat(lxcDHCPDefaults + ".clicd-backup"); err != nil {
			return nil
		}
	}
	data, err := os.ReadFile(lxcDHCPDefaults)
	if err != nil {
		return err
	}
	lines := strings.Split(string(data), "\n")
	managed := `LXC_DHCP_CONFILE="` + lxcDHCPConfig + `"`
	for i, line := range lines {
		setting := strings.TrimSpace(line)
		if setting != `LXC_DHCP_CONFILE=""` && setting != managed {
			continue
		}
		if err := os.MkdirAll(filepath.Dir(lxcDHCPHosts), 0755); err != nil {
			return err
		}
		if err := createDHCPHostFile(lxcDHCPHosts, ""); err != nil {
			return err
		}
		if err := createDHCPHostFile(lxcDHCPConfig, lxcDHCPDirective+"\n"); err != nil {
			return err
		}
		if setting != managed {
			lines[i] = managed
			if err := writeDHCPFile(lxcDHCPDefaults, strings.Join(lines, "\n")); err != nil {
				return err
			}
		}
		if _, err := runningLXCDHCPServer(); err == nil {
			return nil
		}
		ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
		defer cancel()
		if exec.CommandContext(ctx, "systemctl", "is-active", "--quiet", "lxc-net.service").Run() != nil {
			return nil
		}
		active, err := exec.CommandContext(ctx, "lxc-ls", "--active").Output()
		if err != nil || len(strings.TrimSpace(string(active))) > 0 {
			return fmt.Errorf("restart lxc-net.service once all LXC guests are stopped to enable continuous IPv4 allocation")
		}
		return exec.CommandContext(ctx, "systemctl", "restart", "lxc-net.service").Run()
	}
	return nil
}

func createDHCPHostFile(path, contents string) error {
	file, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0644)
	if os.IsExist(err) {
		return nil
	}
	if err != nil {
		return err
	}
	_, err = file.WriteString(contents)
	return errors.Join(err, file.Close())
}

func runningLXCDHCPServer() (lxcDHCPServer, error) {
	for _, path := range []string{"/run/lxc/dnsmasq.pid", "/run/lxc/dnsmasq.lxcbr0.pid"} {
		pid, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		id, err := strconv.Atoi(strings.TrimSpace(string(pid)))
		if err != nil || id <= 1 {
			continue
		}
		pidString := strconv.Itoa(id)
		data, err := os.ReadFile(filepath.Join("/proc", pidString, "cmdline"))
		if err != nil || len(data) == 0 {
			continue
		}
		args := strings.Split(strings.TrimRight(string(data), "\x00"), "\x00")
		pidFile := strings.TrimPrefix(filepath.Clean(dnsmasqOption(args, "pid-file")), "/var")
		if filepath.Base(args[0]) != "dnsmasq" || dnsmasqOption(args, "interface") != "lxcbr0" || pidFile != path {
			continue
		}
		if dnsmasqUsesCLICDHosts(args) {
			return lxcDHCPServer{pid: pidString, leaseFile: dnsmasqOption(args, "dhcp-leasefile"), rangeIPv4: dnsmasqOption(args, "dhcp-range")}, nil
		}
	}
	return lxcDHCPServer{}, fmt.Errorf("continuous IPv4 allocation requires the CLICD DHCP hosts file on lxcbr0; apply the updated LXC network configuration and restart its DHCP service")
}

func dnsmasqUsesCLICDHosts(args []string) bool {
	if dnsmasqOption(args, "dhcp-hostsfile") == lxcDHCPHosts {
		return true
	}
	path := dnsmasqOption(args, "conf-file")
	info, err := os.Stat(path)
	if err != nil || !info.Mode().IsRegular() {
		return false
	}
	data, err := os.ReadFile(path)
	if err != nil {
		return false
	}
	for _, line := range strings.Split(string(data), "\n") {
		if strings.TrimSpace(line) == lxcDHCPDirective {
			return true
		}
	}
	return false
}

func dnsmasqOption(args []string, name string) string {
	for i, arg := range args {
		if value, ok := strings.CutPrefix(arg, "--"+name+"="); ok {
			return value
		}
		if arg == "--"+name && i+1 < len(args) {
			return args[i+1]
		}
	}
	return ""
}

func (s lxcDHCPServer) activeLeases() (map[string]string, error) {
	if s.leaseFile == "" {
		return nil, fmt.Errorf("lxcbr0 dnsmasq has no explicit DHCP lease file")
	}
	info, err := os.Stat(s.leaseFile)
	if err == nil && !info.Mode().IsRegular() {
		return nil, fmt.Errorf("lxcbr0 DHCP lease file is not a regular file")
	}
	data, err := os.ReadFile(s.leaseFile)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read lxcbr0 DHCP leases: %w", err)
	}
	return parseActiveDHCPLeases(string(data), time.Now().Unix()), nil
}

func parseActiveDHCPLeases(data string, now int64) map[string]string {
	leases := make(map[string]string)
	for _, line := range strings.Split(data, "\n") {
		fields := strings.Fields(line)
		if len(fields) < 3 {
			continue
		}
		expiry, err := strconv.ParseInt(fields[0], 10, 64)
		address, ipErr := netip.ParseAddr(fields[2])
		if err == nil && (expiry == 0 || expiry > now) && ipErr == nil && address.Is4() {
			leases[address.String()] = strings.ToLower(fields[1])
		}
	}
	return leases
}

// Reserved and observed IPv4 addresses are tracked separately. DHCP may keep
// a dynamic lease after a guest stops or after its configuration is removed.
func ReserveBatchNATIPv4(configs []ContainerConfig, start string) (*BatchNATIPv4Plan, error) {
	for _, cfg := range configs {
		if config.NormalizeVirtualization(cfg.Virtualization) != config.VirtualizationLXC || cfg.WantsLANIPv4() || !cfg.WantsNAT() {
			return nil, fmt.Errorf("continuous IPv4 allocation is available for LXC with IPv4 NAT")
		}
	}
	lxcDHCPHostsMu.Lock()
	defer lxcDHCPHostsMu.Unlock()
	server, err := runningLXCDHCPServer()
	if err != nil {
		return nil, err
	}
	network, err := dhcpAllocationRange(config.LXCNATNetwork(), server.rangeIPv4)
	if err != nil {
		return nil, err
	}
	leases, err := server.activeLeases()
	if err != nil {
		return nil, err
	}
	reservations, err := readLXCDHCPHosts()
	if err != nil {
		return nil, err
	}
	occupied := make(map[string]bool, len(reservations)+len(leases))
	macs := make(map[string]bool, len(reservations)+len(leases))
	for address, mac := range leases {
		occupied[address], macs[mac] = true, true
	}
	for address, mac := range reservations {
		occupied[address], macs[mac] = true, true
	}
	for _, c := range config.AppConfig.Containers {
		if !c.IsKVM() && c.LANIPv4Mode == "" {
			occupied[c.IP], occupied[c.FixedNATIPv4] = true, true
			macs[strings.ToLower(c.MACAddress)] = true
		}
	}
	neighbors, err := exec.Command("ip", "-j", "-4", "neigh", "show", "dev", "lxcbr0").Output()
	if err != nil {
		return nil, fmt.Errorf("read lxcbr0 IPv4 neighbors: %w", err)
	}
	var entries []struct {
		Address string `json:"dst"`
		MAC     string `json:"lladdr"`
	}
	if err := json.Unmarshal(neighbors, &entries); err != nil {
		return nil, fmt.Errorf("decode lxcbr0 IPv4 neighbors: %w", err)
	}
	for _, entry := range entries {
		if entry.MAC != "" {
			occupied[entry.Address], macs[strings.ToLower(entry.MAC)] = true, true
		}
	}
	plan, err := planBatchNATIPv4(network, start, len(configs), occupied)
	if err != nil {
		return nil, err
	}
	for i, address := range plan.Addresses {
		mac := transferMAC()
		for macs[mac] {
			mac = transferMAC()
		}
		macs[mac] = true
		reservations[address] = mac
		configs[i].FixedNATIPv4, configs[i].FixedNATMAC = address, mac
	}
	if err := writeLXCDHCPHosts(reservations); err != nil {
		return nil, err
	}
	if err := server.reload(); err != nil {
		for _, address := range plan.Addresses {
			delete(reservations, address)
		}
		if rollbackErr := writeLXCDHCPHosts(reservations); rollbackErr != nil {
			return nil, fmt.Errorf("%w; rollback DHCP reservations: %v", err, rollbackErr)
		}
		return nil, err
	}
	return plan, nil
}

func dhcpAllocationRange(network config.NATNetwork, liveRange string) (config.NATNetwork, error) {
	outOfRange := fmt.Errorf("live lxcbr0 DHCP range does not fit the configured IPv4 subnet %s", network.Subnet)
	endpoints := strings.Split(liveRange, ",")
	if len(endpoints) < 2 {
		return network, outOfRange
	}
	start, startErr := netip.ParseAddr(endpoints[0])
	end, endErr := netip.ParseAddr(endpoints[1])
	if startErr != nil || endErr != nil || !start.Is4() || !end.Is4() || start.Compare(end) > 0 ||
		start.Compare(netip.MustParseAddr(network.DHCPStart)) < 0 || end.Compare(netip.MustParseAddr(network.DHCPEnd)) > 0 {
		return network, outOfRange
	}
	network.DHCPStart, network.DHCPEnd = start.String(), end.String()
	return network, nil
}

func planBatchNATIPv4(network config.NATNetwork, start string, count int, occupied map[string]bool) (*BatchNATIPv4Plan, error) {
	first, last := netip.MustParseAddr(network.DHCPStart), netip.MustParseAddr(network.DHCPEnd)
	plan := &BatchNATIPv4Plan{Start: strings.TrimSpace(start)}
	if plan.Start != "" {
		address, err := netip.ParseAddr(plan.Start)
		if err != nil || !address.Is4() || address.Compare(first) < 0 || address.Compare(last) > 0 {
			return nil, fmt.Errorf("preferred start must be an IPv4 address between %s and %s", first, last)
		}
		first = address
	}
	for address := first; count > 0 && address.Compare(last) <= 0; address = address.Next() {
		value := address.String()
		if occupied[value] {
			plan.Skipped = append(plan.Skipped, value)
			plan.Addresses = plan.Addresses[:0]
			continue
		}
		plan.Addresses = append(plan.Addresses, value)
		if len(plan.Addresses) == count {
			return plan, nil
		}
	}
	return nil, fmt.Errorf("no contiguous block of %d free IPv4 addresses between %s and %s", count, first, last)
}

func readLXCDHCPHosts() (map[string]string, error) {
	data, err := os.ReadFile(lxcDHCPHosts)
	if err != nil && !os.IsNotExist(err) {
		return nil, fmt.Errorf("read CLICD DHCP hosts: %w", err)
	}
	hosts := make(map[string]string)
	for _, line := range strings.Split(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		parts := strings.Split(line, ",")
		if len(parts) != 3 || parts[1] != "id:*" || !validNATIPv4Reservation(parts[2], parts[0]) {
			return nil, fmt.Errorf("invalid entry in %s", lxcDHCPHosts)
		}
		if hosts[parts[2]] != "" {
			return nil, fmt.Errorf("duplicate address %s in %s", parts[2], lxcDHCPHosts)
		}
		hosts[parts[2]] = parts[0]
	}
	return hosts, nil
}

func validNATIPv4Reservation(address, mac string) bool {
	ip, ipErr := netip.ParseAddr(address)
	hardware, macErr := net.ParseMAC(mac)
	return ipErr == nil && ip.Is4() && ip.String() == address && macErr == nil && len(hardware) == 6 && hardware.String() == mac
}

func writeLXCDHCPHosts(hosts map[string]string) error {
	var records []string
	for address, mac := range hosts {
		if !validNATIPv4Reservation(address, mac) {
			return fmt.Errorf("invalid CLICD IPv4 reservation")
		}
		records = append(records, mac+",id:*,"+address)
	}
	sort.Strings(records)
	contents := "# Managed by CLICD.\n" + strings.Join(records, "\n") + "\n"
	return writeDHCPFile(lxcDHCPHosts, contents)
}

func writeDHCPFile(path, contents string) error {
	file, err := os.CreateTemp(filepath.Dir(path), ".clicd-dhcp-*")
	if err != nil {
		return err
	}
	defer os.Remove(file.Name())
	if err = file.Chmod(0644); err == nil {
		if _, err = file.WriteString(contents); err == nil {
			err = file.Sync()
		}
	}
	if closeErr := file.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(file.Name(), path)
}

func (s lxcDHCPServer) reload() error {
	if out, err := exec.Command("kill", "-HUP", s.pid).CombinedOutput(); err != nil {
		return fmt.Errorf("reload lxcbr0 DHCP hosts: %w: %s", err, strings.TrimSpace(string(out)))
	}
	return nil
}

func ReleaseUnusedNATIPv4(address, mac string) {
	if !validNATIPv4Reservation(address, mac) {
		return
	}
	lxcDHCPHostsMu.Lock()
	defer lxcDHCPHostsMu.Unlock()
	for _, c := range config.AppConfig.Containers {
		if c.FixedNATIPv4 == address && c.MACAddress == mac {
			return
		}
	}
	hosts, err := readLXCDHCPHosts()
	if err == nil && hosts[address] == mac {
		delete(hosts, address)
		if err = writeLXCDHCPHosts(hosts); err == nil {
			if server, serverErr := runningLXCDHCPServer(); serverErr == nil {
				err = server.reload()
			}
		}
	}
	if err != nil {
		fmt.Printf("Release unused LXC DHCP reservation %s failed: %v\n", address, err)
	}
}

func RestoreNATIPv4Reservations(tasks []ContainerConfig) error {
	lxcDHCPHostsMu.Lock()
	defer lxcDHCPHostsMu.Unlock()
	hosts := make(map[string]string)
	for _, c := range config.AppConfig.Containers {
		if c.FixedNATIPv4 != "" {
			hosts[c.FixedNATIPv4] = c.MACAddress
		}
	}
	for _, cfg := range tasks {
		if cfg.FixedNATIPv4 == "" {
			continue
		}
		if mac := hosts[cfg.FixedNATIPv4]; mac != "" && mac != cfg.FixedNATMAC {
			return fmt.Errorf("conflicting restored LXC DHCP reservation for %s", cfg.FixedNATIPv4)
		}
		hosts[cfg.FixedNATIPv4] = cfg.FixedNATMAC
	}
	previous, err := readLXCDHCPHosts()
	if err != nil || maps.Equal(previous, hosts) {
		return err
	}
	if err := writeLXCDHCPHosts(hosts); err != nil {
		return err
	}
	if server, err := runningLXCDHCPServer(); err == nil {
		return server.reload()
	}
	return nil
}

func verifyNATIPv4Reservation(address, mac string) error {
	if address == "" && mac == "" {
		return nil
	}
	if !validNATIPv4Reservation(address, mac) {
		return fmt.Errorf("invalid CLICD IPv4 reservation")
	}
	lxcDHCPHostsMu.Lock()
	defer lxcDHCPHostsMu.Unlock()
	hosts, err := readLXCDHCPHosts()
	if err != nil {
		return err
	}
	if hosts[address] != mac {
		return fmt.Errorf("LXC DHCP reservation missing for %s", address)
	}
	server, err := runningLXCDHCPServer()
	if err != nil {
		return err
	}
	leases, err := server.activeLeases()
	if err != nil {
		return err
	}
	if lease := leases[address]; lease != "" && lease != mac {
		return fmt.Errorf("reserved LXC address %s has a conflicting DHCP lease", address)
	}
	return nil
}

func (m *Manager) useReservedNATIPv4MAC(lxcName, address, mac string) error {
	if address == "" && mac == "" {
		return nil
	}
	if err := verifyNATIPv4Reservation(address, mac); err != nil {
		return err
	}
	path := filepath.Join(m.LxcPath, lxcName, "config")
	data, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	key := "lxc.net.0.hwaddr"
	lines := strings.Split(string(data), "\n")
	updated := make([]string, 0, len(lines)+1)
	for _, line := range lines {
		left, _, _ := strings.Cut(line, "=")
		if strings.TrimSpace(left) != key {
			updated = append(updated, line)
		}
	}
	updated = append(updated, key+" = "+mac, "")
	return os.WriteFile(path, []byte(strings.Join(updated, "\n")), 0644)
}

func (m *Manager) checkReservedNATIPv4(id int, actual string) error {
	c := config.FindContainer(id)
	if c == nil || c.FixedNATIPv4 == "" || c.FixedNATIPv4 == actual {
		return nil
	}
	mismatch := fmt.Errorf("expected reserved IPv4 %s, got %q from LXC DHCP", c.FixedNATIPv4, actual)
	return errors.Join(mismatch, m.StopContainer(id))
}
