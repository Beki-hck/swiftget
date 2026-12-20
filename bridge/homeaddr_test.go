package bridge

import (
	"net"
	"os/exec"
	"reflect"
	"strings"
	"testing"
	"time"
)

// A PC with cable and Wi-Fi on the same router, which never passes
// anything between its cable sockets and its Wi-Fi. The phone is on Wi-Fi, so
// the link must use the Wi-Fi address, and made-up connections are left out.
func TestHomeAddrWifiFirst(t *testing.T) {
	all := []homeIP{
		{"vEthernet (WSL (Hyper-V firewall))", "172.20.112.1"},
		{"vEthernet (Default Switch)", "192.168.32.1"},
		{"Local Area Connection* 2", "169.254.216.252"},
		{"Ethernet", "192.168.1.2"},
		{"Wi-Fi", "192.168.1.6"},
		{"VPN - VPN Client", "10.8.0.2"},
		{"Ethernet", "fe80::1"},
	}
	got, _ := orderHome(all, "192.168.1.2", nil)
	if want := []string{"192.168.1.6", "192.168.1.2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("addresses %v, want %v", got, want)
	}
	// Cable only (Wi-Fi off): the cable address.
	got, _ = orderHome(all[:5:5][:4], "192.168.1.2", nil)
	if want := []string{"192.168.1.2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cable only: %v, want %v", got, want)
	}
	// Two cable connections: the one Windows uses for the internet first.
	got, _ = orderHome([]homeIP{{"Ethernet 2", "10.0.0.5"}, {"Ethernet", "192.168.1.2"}}, "192.168.1.2", nil)
	if want := []string{"192.168.1.2", "10.0.0.5"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("two cables: %v, want %v", got, want)
	}
	// Wi-Fi that Windows treats as Public (a cafe): left out, the cable stays.
	got, only := orderHome(all, "192.168.1.2", map[string]bool{"Wi-Fi": true})
	if want := []string{"192.168.1.2"}; !reflect.DeepEqual(got, want) || only {
		t.Fatalf("public Wi-Fi: %v %v, want %v", got, only, want)
	}
	// Only a Public network: nothing, and it says why.
	got, only = orderHome([]homeIP{{"Wi-Fi", "10.1.2.3"}}, "10.1.2.3", map[string]bool{"Wi-Fi": true})
	if len(got) != 0 || !only {
		t.Fatalf("public only: %v %v", got, only)
	}
}

// On a Public network the phone remote does not start, and one that was
// listening at home stops (its door is closed).
func TestRemoteOffOnPublicNetwork(t *testing.T) {
	a, _ := newTestApp(t)
	oldAddr, oldPublic, oldListen := PhoneAddr, publicIfaces, phoneListen
	defer func() { PhoneAddr, publicIfaces, phoneListen = oldAddr, oldPublic, oldListen }()
	PhoneAddr = nil
	var asked []string // the addresses it wanted; really opened on this computer only
	phoneListen = func(network, addr string) (net.Listener, error) {
		asked = append(asked, addr)
		return oldListen(network, "127.0.0.1:0")
	}
	public := map[string]bool{}
	publicIfaces = func() (map[string]bool, error) { return public, nil }
	hosts, err := homeAddrs()
	if err != nil {
		t.Skip("no home network here:", err)
	}
	p, host, err := a.phone()
	if err != nil {
		t.Fatal(err)
	}
	if host != hosts[0] || len(p.lns) == 0 || len(asked) != len(hosts) || !strings.HasPrefix(asked[0], hosts[0]+":") {
		t.Fatalf("%s %v %v", host, p.lns, asked)
	}
	door := p.ln.Addr().String()
	// Every connection is now Public.
	ifs, _ := net.Interfaces()
	for _, i := range ifs {
		public[i.Name] = true
	}
	if _, _, err := a.phone(); err != errPublicOnly {
		t.Fatalf("on a public network: %v", err)
	}
	if c, err := net.DialTimeout("tcp", door, time.Second); err == nil {
		c.Close()
		t.Fatal("the door is still open on a public network")
	}
	if _, err := a.StartRemote(); err == nil || !strings.Contains(err.Error(), "Public") {
		t.Fatalf("remote started on a public network: %v", err)
	}
}

// Windows answers which networks are Public on this PC (Network List Manager).
func TestWindowsPublicIfaces(t *testing.T) {
	public, err := windowsPublicIfaces()
	if err != nil {
		t.Fatal(err)
	}
	t.Log("public connections:", public)
	// The same answer as Windows' own Get-NetConnectionProfile.
	out, err := exec.Command("powershell", "-NoProfile", "-Command",
		"Get-NetConnectionProfile | Where-Object NetworkCategory -eq 'Public' | ForEach-Object InterfaceAlias").Output()
	if err != nil {
		t.Skip("PowerShell could not say:", err)
	}
	want := map[string]bool{}
	for _, l := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if l = strings.TrimSpace(l); l != "" {
			want[l] = true
		}
	}
	if !reflect.DeepEqual(public, want) {
		t.Fatalf("public connections %v, Windows says %v", public, want)
	}
	names, err := adapterNames()
	if err != nil || len(names) == 0 {
		t.Fatalf("adapters: %v %v", names, err)
	}
}

// The real addresses of this PC: every one listed is a home address the
// remote can listen on.
func TestHomeAddrsListen(t *testing.T) {
	hosts, err := homeAddrs()
	if err != nil {
		t.Skip("no home network here:", err)
	}
	t.Log("home addresses:", hosts)
}
