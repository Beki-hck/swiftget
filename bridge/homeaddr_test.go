package bridge

import (
	"reflect"
	"testing"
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
	got := orderHome(all, "192.168.1.2")
	if want := []string{"192.168.1.6", "192.168.1.2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("addresses %v, want %v", got, want)
	}
	// Cable only (Wi-Fi off): the cable address.
	got = orderHome(all[:5:5][:4], "192.168.1.2")
	if want := []string{"192.168.1.2"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("cable only: %v, want %v", got, want)
	}
	// Two cable connections: the one Windows uses for the internet first.
	got = orderHome([]homeIP{{"Ethernet 2", "10.0.0.5"}, {"Ethernet", "192.168.1.2"}}, "192.168.1.2")
	if want := []string{"192.168.1.2", "10.0.0.5"}; !reflect.DeepEqual(got, want) {
		t.Fatalf("two cables: %v, want %v", got, want)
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
