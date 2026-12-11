package instances

import (
	"reflect"
	"testing"
)

const probeOut = `Main:
  +-- 0.0.0.0/0 3 0 5
     |-- 0.0.0.0
        /0 universe UNICAST
     +-- 127.0.0.0/8 2 0 2
        |-- 127.0.0.1
           /32 host LOCAL
     |-- 172.17.0.1
        /32 host LOCAL
     |-- 192.168.1.10
        /32 host LOCAL
Local:
     |-- 192.168.1.10
        /32 host LOCAL
@@ROUTE
Iface	Destination	Gateway 	Flags	RefCnt	Use	Metric	Mask		MTU	Window	IRTT
eth0	00000000	0101A8C0	0003	0	0	0	00000000	0	0	0
eth0	0001A8C0	00000000	0001	0	0	0	00FFFFFF	0	0	0
docker0	000011AC	00000000	0001	0	0	0	0000FFFF	0	0	0
@@INET6
00000000000000000000000000000001 01 80 10 80       lo
fe800000000000000000000000000001 02 40 20 80     eth0
20010db8000000000000000000000010 02 40 00 00     eth0
`

func TestParseHostAddrs(t *testing.T) {
	got := parseHostAddrs(probeOut)
	want := []DetectedAddr{
		{IP: "192.168.1.10", Iface: "eth0"},
		{IP: "2001:db8::10", Iface: "eth0"},
		{IP: "172.17.0.1", Iface: "docker0", Bridge: true},
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("got %+v\nwant %+v", got, want)
	}
}

func TestSetHostAddrs(t *testing.T) {
	m, err := Open(t.TempDir(), nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if l, _ := m.HostAddrs(); len(l) != 0 {
		t.Fatalf("liste initiale %v", l)
	}
	for _, bad := range [][]HostAddr{
		{{Name: "", IP: "10.0.0.1"}},
		{{Name: "x", IP: "nope"}},
		{{Name: "x", IP: "0.0.0.0"}},
		{{Name: "x", IP: "127.0.0.1"}},
		{{Name: "a", IP: "10.0.0.1"}, {Name: "A", IP: "10.0.0.2"}},
		{{Name: "a", IP: "10.0.0.1"}, {Name: "b", IP: "10.0.0.1"}},
	} {
		if _, err := m.SetHostAddrs(bad); err == nil {
			t.Errorf("%v accepté", bad)
		}
	}
	if _, err := m.SetHostAddrs([]HostAddr{{Name: " LAN ", IP: " 192.168.1.10 "}}); err != nil {
		t.Fatal(err)
	}
	l, _ := m.HostAddrs()
	if !reflect.DeepEqual(l, []HostAddr{{Name: "LAN", IP: "192.168.1.10"}}) {
		t.Fatalf("relu %v", l)
	}
}
