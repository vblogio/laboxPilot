package instances

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"
)

func TestSetMounts(t *testing.T) {
	ctx := context.Background()
	eng := &fakeEngine{}
	m, _ := Open(t.TempDir(), eng, images)
	if err := m.SetWorkRoot("/srv/work"); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"web", "db"} {
		if _, err := m.Create(ctx, n, "debian", Options{}); err != nil {
			t.Fatal(err)
		}
	}
	eng.calls = nil
	in := []Mount{
		{Source: "laboxpilot-web-data", Target: "/srv/data/"},
		{Source: "/srv/work/partage", Target: "/mnt/partage", ReadOnly: true},
	}
	inst, recreated, err := m.SetMounts(ctx, "web", in, true)
	if err != nil || !recreated {
		t.Fatalf("SetMounts = %+v %v %v", inst, recreated, err)
	}
	want := []Mount{
		{Type: "volume", Source: "laboxpilot-web-data", Target: "/srv/data"},
		{Type: "bind", Source: "/srv/work/partage", Target: "/mnt/partage", ReadOnly: true},
	}
	if !slices.Equal(inst.Mounts, want) {
		t.Fatalf("mounts = %+v", inst.Mounts)
	}
	if !slices.Equal(afterCommit(t, eng.calls), []string{"ctr-laboxpilot-web", "ctr+laboxpilot-web", "start laboxpilot-web"}) {
		t.Fatalf("appels = %v", eng.calls)
	}
	if got := eng.specs["laboxpilot-web"].Binds; !slices.Equal(got, []string{"laboxpilot-web-work:/work", "laboxpilot-web-data:/srv/data", "/srv/work/partage:/mnt/partage:ro"}) {
		t.Fatalf("binds = %v", got)
	}
	if got, _ := m.Get("web"); !slices.Equal(got.Mounts, want) {
		t.Fatalf("non persisté : %+v", got)
	}
	c := inst.Compose()
	for _, s := range []string{"      - vol1:/srv/data\n", "      - /srv/work/partage:/mnt/partage:ro  # dossier de l'hôte", "  vol1:\n    name: laboxpilot-web-data"} {
		if !strings.Contains(c, s) {
			t.Fatalf("%q absent du compose :\n%s", s, c)
		}
	}
	// Même liste : rien n'est recréé.
	eng.calls = nil
	if _, recreated, err := m.SetMounts(ctx, "web", want, false); err != nil || recreated || len(eng.calls) != 0 {
		t.Fatalf("idempotence : %v %v %v", recreated, err, eng.calls)
	}
	// Un utilisateur garde le dossier monté par l'administrateur et ajoute un volume à lui.
	user := append(slices.Clone(want), Mount{Type: "volume", Source: "laboxpilot-web-cache", Target: "/home/agent/.cache"})
	if _, _, err := m.SetMounts(ctx, "web", user, false); err != nil {
		t.Fatal(err)
	}
	// Purge : volumes laboxpilot-web-* seulement, jamais le dossier de l'hôte.
	eng.calls = nil
	if err := m.Remove(ctx, "web", true); err != nil {
		t.Fatal(err)
	}
	for _, c := range []string{"vol-laboxpilot-web-data", "vol-laboxpilot-web-cache"} {
		if !slices.Contains(eng.calls, c) {
			t.Fatalf("%s absent : %v", c, eng.calls)
		}
	}
	for _, c := range eng.calls {
		if strings.Contains(c, "partage") {
			t.Fatalf("dossier de l'hôte touché : %v", eng.calls)
		}
	}
}

func TestSetMountsValidation(t *testing.T) {
	ctx := context.Background()
	m, _ := Open(t.TempDir(), &fakeEngine{}, images)
	if err := m.SetBindRoots([]string{"/srv/a", "/data/b"}); err != nil {
		t.Fatal(err)
	}
	for _, n := range []string{"dev", "autre"} {
		if _, err := m.Create(ctx, n, "debian", Options{}); err != nil {
			t.Fatal(err)
		}
	}
	if _, _, err := m.SetMounts(ctx, "autre", []Mount{{Source: "laboxpilot-autre-x", Target: "/x"}}, true); err != nil {
		t.Fatal(err)
	}
	bad := []struct {
		mounts []Mount
		admin  bool
	}{
		{[]Mount{{Source: "v", Target: "relatif"}}, true},
		{[]Mount{{Source: "v", Target: "/"}}, true},
		{[]Mount{{Source: "v", Target: "/work"}}, true},
		{[]Mount{{Source: "v", Target: "/work/sous"}}, true},
		{[]Mount{{Source: "v", Target: "/etc/app"}}, true},
		{[]Mount{{Source: "v", Target: "/usr"}}, true},
		{[]Mount{{Source: "v", Target: "/a:b"}}, true},
		{[]Mount{{Source: "v", Target: "/a/../etc"}}, true},
		{[]Mount{{Source: "v", Target: "/a"}, {Source: "w", Target: "/a/"}}, true},
		{[]Mount{{Source: "laboxpilot-autre-work", Target: "/a"}}, true}, // volume de travail
		{[]Mount{{Source: "-x", Target: "/a"}}, true},
		{[]Mount{{Type: "nfs", Source: "x", Target: "/a"}}, true},
		{[]Mount{{Source: "/srv/ailleurs", Target: "/a"}}, true}, // hors racines
		{[]Mount{{Source: "/srv/a/../../etc", Target: "/a"}}, true},
		{[]Mount{{Source: "/srv/a/x", Target: "/a"}}, false},           // bind : administrateurs
		{[]Mount{{Source: "data", Target: "/a"}}, false},               // préfixe imposé
		{[]Mount{{Source: "laboxpilot-dev-", Target: "/a"}}, false},    // préfixe seul
		{[]Mount{{Source: "laboxpilot-autre-x", Target: "/a"}}, false}, // volume d'une autre instance
	}
	for _, b := range bad {
		if _, _, err := m.SetMounts(ctx, "dev", b.mounts, b.admin); !errors.Is(err, ErrInvalid) {
			t.Fatalf("%+v admin=%v : err = %v", b.mounts, b.admin, err)
		}
	}
	ok := []Mount{{Source: "/data/b/projet", Target: "/srv/p"}, {Source: "laboxpilot-autre-x", Target: "/x"}, {Source: "partage", Target: "/opt/partage"}}
	if _, _, err := m.SetMounts(ctx, "dev", ok, true); err != nil {
		t.Fatal(err)
	}
	if _, _, err := m.SetMounts(ctx, "absente", nil, true); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v", err)
	}
	// Sans BIND_ROOTS ni WORK_ROOT : bind désactivé.
	m.bindRoots = nil
	if _, _, err := m.SetMounts(ctx, "autre", []Mount{{Source: "/srv/a/x", Target: "/a"}}, true); !errors.Is(err, ErrInvalid) || !strings.Contains(err.Error(), "désactivé") {
		t.Fatalf("err = %v", err)
	}
	if err := m.SetBindRoots([]string{"/"}); err == nil {
		t.Fatal("BIND_ROOTS=/ accepté")
	}
}

func TestParseMount(t *testing.T) {
	for s, want := range map[string]Mount{
		"data:/srv/data":   {Type: "volume", Source: "data", Target: "/srv/data"},
		"/srv/x:/mnt/x:ro": {Type: "bind", Source: "/srv/x", Target: "/mnt/x", ReadOnly: true},
		"/srv/x:/mnt/x:rw": {Type: "bind", Source: "/srv/x", Target: "/mnt/x"},
	} {
		if got, err := ParseMount(s); err != nil || got != want {
			t.Fatalf("%s : %+v %v", s, got, err)
		}
	}
	for _, s := range []string{"data", "a:b:c", "a:b:c:d"} {
		if _, err := ParseMount(s); err == nil {
			t.Fatalf("%s accepté", s)
		}
	}
}
