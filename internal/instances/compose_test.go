package instances

import (
	"strings"
	"testing"
)

func TestCompose(t *testing.T) {
	i := Instance{Name: "web", Image: "laboxpilot/ubuntu:24.04", MemoryMB: 2048, CPUs: 1.5, Pids: 512, RootCaps: true,
		Ports: []Port{{IP: "127.0.0.1", Host: 8080, Container: 80, Proto: "tcp"}}}
	c := i.Compose()
	for _, want := range []string{
		"  web:\n", "image: laboxpilot/ubuntu:24.04", "container_name: laboxpilot-web", "user: agent",
		"mem_limit: 2048m", "cpus: 1.5", "pids_limit: 512", "cap_drop: [ALL]", "cap_add: [CHOWN, DAC_OVERRIDE",
		"      - no-new-privileges:true", "      - work:/work", `      - "127.0.0.1:8080:80/tcp"`,
		`laboxpilot.managed: "true"`, "name: laboxpilot-web-work", "name: laboxpilot-web\n    driver: bridge",
		`command: [sleep, infinity]`, "environment:\n      - LANG=C.UTF-8",
	} {
		if !strings.Contains(c, want) {
			t.Fatalf("%q absent de :\n%s", want, c)
		}
	}
	if got := yq("a: b"); got != `"a: b"` {
		t.Fatalf("yq = %s", got)
	}
	if got := yq("on"); got != `"on"` {
		t.Fatalf("yq = %s", got)
	}
	// Sans root ni port : pas de cap_add ni de ports.
	i.RootCaps, i.Ports = false, nil
	if c := i.Compose(); strings.Contains(c, "cap_add") || strings.Contains(c, "ports:") {
		t.Fatalf("inattendu :\n%s", c)
	}
}
