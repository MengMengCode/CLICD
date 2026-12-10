package kvm

import (
	"bytes"
	"log"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"

	"clicd/internal/config"
)

func TestKVMIPv6NAT66InvalidSettingWarnsOnce(t *testing.T) {
	kvmIPv6NAT66Warning = sync.Once{}
	t.Cleanup(func() { kvmIPv6NAT66Warning = sync.Once{} })
	var output bytes.Buffer
	previous := log.Writer()
	log.SetOutput(&output)
	t.Cleanup(func() { log.SetOutput(previous) })

	t.Setenv("CLICD_KVM_IPV6_NAT66", " \t ")
	if !kvmIPv6NAT66Enabled() || output.Len() != 0 {
		t.Fatalf("blank setting should silently keep NAT66, log: %q", output.String())
	}
	const invalid = "off\nunexpected log line"
	t.Setenv("CLICD_KVM_IPV6_NAT66", invalid)
	for i := 0; i < 2; i++ {
		if !kvmIPv6NAT66Enabled() {
			t.Fatal("invalid setting should keep NAT66 enabled")
		}
	}
	message := output.String()
	if strings.Count(message, "CLICD_KVM_IPV6_NAT66") != 1 || !strings.Contains(message, "NAT66 remains enabled") || strings.Contains(message, "unexpected log line") {
		t.Fatalf("expected one warning with fallback, without the raw invalid value; got %q", message)
	}
}

func TestKVMIPv6RuntimeEgress(t *testing.T) {
	for _, tc := range []struct {
		name       string
		nat66      string
		legacy     int
		wantRules  int
		noNATCalls bool
		teardown   bool
	}{
		{name: "unset preserves default NAT egress", wantRules: 1},
		{name: "invalid setting preserves default NAT egress", nat66: "invalid", wantRules: 1},
		{name: "explicit NAT keeps shared egress", nat66: "1", wantRules: 1},
		{name: "default NAT keeps an existing rule without duplicating it", legacy: 1, wantRules: 1},
		{name: "explicit routing does not install NAT", nat66: "0", noNATCalls: true},
		{name: "whitespace around 0 still enables routing", nat66: " 	0 ", noNATCalls: true},
		{name: "explicit routing leaves preexisting NAT rules untouched", nat66: "0", legacy: 2, wantRules: 2, noNATCalls: true},
		{name: "explicit routing teardown leaves preexisting NAT rules untouched", nat66: "0", legacy: 2, wantRules: 2, noNATCalls: true, teardown: true},
		{name: "default NAT teardown still removes matching rules", legacy: 2, teardown: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			const address = "2001:db8:100::2003"
			const uplink = "uplink0"
			dir := t.TempDir()
			t.Setenv("PATH", dir) // Never execute a real network command.
			t.Setenv("CLICD_KVM_IPV6_NAT66", tc.nat66)
			t.Setenv("CLICD_TEST_DIR", dir)
			t.Setenv("CLICD_TEST_NAT_RULE", "-s "+address+"/128 -o "+uplink+" -j MASQUERADE")
			files := map[string]string{
				"sysctl": "#!/bin/sh\nexit 0\n",
				"ip":     "#!/bin/sh\nprintf '%s\\n' \"$*\" >> \"$CLICD_TEST_DIR/ip.log\"\n",
				"nat":    strconv.Itoa(tc.legacy) + "\n",
				"ip6tables": `#!/bin/sh
set -eu
if [ "${1-}" != -t ] || [ "${2-}" != nat ]; then
    [ "${1-}" != -D ]
    exit $?
fi
printf '%s\n' "$*" >> "$CLICD_TEST_DIR/nat.log"
operation=$3
shift 3
if [ "$operation" = -I ] && [ "${1-} ${2-}" = 'POSTROUTING 1' ]; then
    shift 2
elif [ "${1-}" = POSTROUTING ]; then
    shift
else
    printf '%s\n' "$operation $*" >> "$CLICD_TEST_DIR/unexpected-nat"
    exit 2
fi
if [ "$*" != "$CLICD_TEST_NAT_RULE" ]; then
    printf '%s\n' "$operation $*" >> "$CLICD_TEST_DIR/unexpected-nat"
    exit 2
fi
read -r count < "$CLICD_TEST_DIR/nat"
case "$operation" in
    -C) [ "$count" -gt 0 ] ;;
    -I) printf '%s\n' "$(( count + 1 ))" > "$CLICD_TEST_DIR/nat" ;;
    -D) [ "$count" -gt 0 ] || exit 1
        printf '%s\n' "$(( count - 1 ))" > "$CLICD_TEST_DIR/nat" ;;
    *)  printf '%s\n' "$operation $*" >> "$CLICD_TEST_DIR/unexpected-nat"; exit 2 ;;
esac
`,
			}
			for name, data := range files {
				if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0o700); err != nil {
					t.Fatal(err)
				}
			}
			vm := &config.Container{
				Status:        "stopped", // Do not invoke a Guest Agent or rule reconciler.
				IPv6Interface: uplink,
				IPv6Addresses: []config.IPv6Assignment{{Address: address, Interface: uplink, PrefixLen: 64}},
			}
			m := &Manager{}
			for i := 0; i < 2; i++ { // A subsequent runtime sync must be idempotent.
				if err := m.applyIPv6Runtime(vm); err != nil {
					t.Fatal(err)
				}
			}
			if tc.teardown {
				removeKVMIPv6Runtime(vm)
			}
			if tc.noNATCalls {
				if log, err := os.ReadFile(filepath.Join(dir, "nat.log")); !os.IsNotExist(err) {
					t.Fatalf("routed mode invoked NAT commands: %s (read error: %v)", log, err)
				}
			}
			if log, err := os.ReadFile(filepath.Join(dir, "unexpected-nat")); !os.IsNotExist(err) {
				t.Fatalf("unexpected NAT commands: %s (read error: %v)", log, err)
			}
			rules, err := os.ReadFile(filepath.Join(dir, "nat"))
			if err != nil || strings.TrimSpace(string(rules)) != strconv.Itoa(tc.wantRules) {
				t.Fatalf("NAT66 rules after IPv6 synchronization: got %q, want %d (read error: %v)", strings.TrimSpace(string(rules)), tc.wantRules, err)
			}
			log, err := os.ReadFile(filepath.Join(dir, "ip.log"))
			if err != nil {
				t.Fatal(err)
			}
			for _, command := range []string{
				"-6 route replace " + address + "/128 dev virbr0\n",
				"-6 neigh replace proxy " + address + " dev " + uplink + "\n",
			} {
				if !strings.Contains(string(log), command) {
					t.Errorf("missing IPv6 forwarding setup: %s", command)
				}
			}
		})
	}
}
