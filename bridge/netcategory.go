package bridge

import (
	"errors"
	"runtime"
	"strings"
	"syscall"
	"unsafe"

	ole "github.com/go-ole/go-ole"
	"github.com/go-ole/go-ole/oleutil"
	"golang.org/x/sys/windows"
)

// Windows sorts every network a computer joins into Private (home, work) or
// Public (cafe, airport, hotel). The phone remote and "Send to phone" use
// plain links, which anyone else on a Public network could catch, so they
// only listen on Private (or company "Domain") networks.

// publicIfaces lists the connections ("Wi-Fi", "Ethernet"...) that Windows
// treats as Public. The tests swap it.
var publicIfaces = windowsPublicIfaces

// errPublicOnly: the computer is only on Public networks.
var errPublicOnly = errors.New("Windows treats this network as Public (like the Wi-Fi in a cafe), so the phone remote and Send to phone are off on it: others on the same network could catch the link. " +
	"If this is your own home network, make it Private: Windows Settings > Network & internet > Wi-Fi (or Ethernet) > your network > Network profile type: Private.")

// windowsPublicIfaces asks Windows' Network List Manager for the category of
// each connected network and gives back the names of the Public ones.
func windowsPublicIfaces() (map[string]bool, error) {
	type answer struct {
		public map[string]bool
		err    error
	}
	ch := make(chan answer, 1)
	go func() {
		// COM needs a thread of its own; it is never handed back, so it
		// ends with this goroutine and nothing else sees its COM state.
		runtime.LockOSThread()
		p, err := nlmPublic()
		ch <- answer{p, err}
	}()
	a := <-ch
	return a.public, a.err
}

func nlmPublic() (map[string]bool, error) {
	if err := ole.CoInitializeEx(0, ole.COINIT_APARTMENTTHREADED); err != nil {
		if oe, ok := err.(*ole.OleError); !ok || oe.Code() != 1 { // 1 = S_FALSE: already started
			return nil, err
		}
	}
	defer ole.CoUninitialize()
	unk, err := ole.CreateInstance(ole.NewGUID("{DCB00C01-570F-4A9B-8D69-199FDBA5723B}"), ole.IID_IUnknown)
	if err != nil {
		return nil, err
	}
	defer unk.Release()
	nlm, err := unk.QueryInterface(ole.IID_IDispatch)
	if err != nil {
		return nil, err
	}
	defer nlm.Release()
	v, err := oleutil.CallMethod(nlm, "GetNetworkConnections")
	if err != nil {
		return nil, err
	}
	defer v.Clear()
	category := map[string]int{} // adapter GUID -> 0 Public, 1 Private, 2 Domain
	err = oleutil.ForEach(v.ToIDispatch(), func(item *ole.VARIANT) error {
		defer item.Clear()
		c, err := asDispatch(item)
		if err != nil {
			return err
		}
		defer c.Release()
		guid, err := adapterID(c)
		if err != nil {
			return err
		}
		n, err := oleutil.CallMethod(c, "GetNetwork")
		if err != nil {
			return err
		}
		defer n.Clear()
		nd, err := asDispatch(n)
		if err != nil {
			return err
		}
		defer nd.Release()
		cat, err := oleutil.CallMethod(nd, "GetCategory")
		if err != nil {
			return err
		}
		category[guid] = int(cat.Val)
		cat.Clear()
		return nil
	})
	if err != nil {
		return nil, err
	}
	names, err := adapterNames()
	if err != nil {
		return nil, err
	}
	public := map[string]bool{}
	for guid, c := range category {
		if c == 0 {
			if name, ok := names[guid]; ok {
				public[name] = true
			}
		}
	}
	return public, nil
}

// iidNetworkConnection is INetworkConnection.
var iidNetworkConnection = ole.NewGUID("{DCB00005-570F-4A9B-8D69-199FDBA5723B}")

// adapterID calls INetworkConnection::GetAdapterId. It hands back a GUID,
// which scripting (IDispatch) cannot carry, so it is called directly: the
// 13th entry of the interface's table (IUnknown 3 + IDispatch 4, then
// GetNetwork, IsConnectedToInternet, IsConnected, GetConnectivity,
// GetConnectionId, GetAdapterId).
func adapterID(c *ole.IDispatch) (string, error) {
	u, err := c.QueryInterface(iidNetworkConnection)
	if err != nil {
		return "", err
	}
	defer u.Release()
	vtbl := *(**[13]uintptr)(unsafe.Pointer(u))
	var g ole.GUID
	hr, _, _ := syscall.SyscallN(vtbl[12], uintptr(unsafe.Pointer(u)), uintptr(unsafe.Pointer(&g)))
	if hr != 0 {
		return "", ole.NewError(hr)
	}
	return strings.ToUpper(g.String()), nil
}

// asDispatch gives the scriptable side of a COM object in v (the list hands
// out its items as plain IUnknown).
func asDispatch(v *ole.VARIANT) (*ole.IDispatch, error) {
	switch v.VT {
	case ole.VT_DISPATCH:
		if d := v.ToIDispatch(); d != nil {
			d.AddRef()
			return d, nil
		}
	case ole.VT_UNKNOWN:
		if u := v.ToIUnknown(); u != nil {
			return u.QueryInterface(ole.IID_IDispatch)
		}
	}
	return nil, errors.New("Windows' network list gave something unexpected")
}

// adapterNames maps each network adapter's GUID ("{...}", upper case) to the
// name Windows shows for it, which is also Go's net.Interface Name.
func adapterNames() (map[string]string, error) {
	size := uint32(16 << 10)
	for range 3 {
		buf := make([]byte, size)
		first := (*windows.IpAdapterAddresses)(unsafe.Pointer(&buf[0]))
		err := windows.GetAdaptersAddresses(windows.AF_UNSPEC, windows.GAA_FLAG_SKIP_ANYCAST|windows.GAA_FLAG_SKIP_MULTICAST|windows.GAA_FLAG_SKIP_DNS_SERVER, 0, first, &size)
		if err == windows.ERROR_BUFFER_OVERFLOW {
			continue
		}
		if err != nil {
			return nil, err
		}
		out := map[string]string{}
		for a := first; a != nil; a = a.Next {
			out[strings.ToUpper(windows.BytePtrToString(a.AdapterName))] = windows.UTF16PtrToString(a.FriendlyName)
		}
		return out, nil
	}
	return nil, errors.New("could not list the network adapters")
}
