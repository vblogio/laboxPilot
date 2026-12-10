package web

import (
	"context"
	"encoding/json"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

func (f *fakeEngine) Commit(_ context.Context, c, repo, tag string, labels map[string]string) (string, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	if _, ok := f.running[c]; !ok {
		return "", &docker.Error{Status: 404, Message: "absent"}
	}
	f.images = append(f.images, docker.Image{ID: repo + tag, RepoTags: []string{repo + ":" + tag}, Created: int64(1_700_000_000 + len(f.images)), Labels: labels})
	return repo + tag, nil
}

func (f *fakeEngine) ListImages(_ context.Context, labels ...string) ([]docker.Image, error) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []docker.Image
	for _, im := range f.images {
		if !slices.ContainsFunc(labels, func(l string) bool { k, v, _ := strings.Cut(l, "="); return im.Labels[k] != v }) {
			out = append(out, im)
		}
	}
	return out, nil
}

func (f *fakeEngine) LayerSize(context.Context, string) (int64, error) { return 4096, nil }

func (f *fakeEngine) RemoveImage(_ context.Context, ref string) error {
	f.mu.Lock()
	defer f.mu.Unlock()
	f.images = slices.DeleteFunc(f.images, func(im docker.Image) bool { return slices.Contains(im.RepoTags, ref) })
	return nil
}

func TestSnapshots(t *testing.T) {
	ts, _ := setup(t)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	admin.want(201, "POST", "/api/admin/users", map[string]string{"username": "bob", "name": "Bob", "password": "motdepasse-bob-1"})
	bob := login(t, ts.URL, "bob", "motdepasse-bob-1")
	bob.want(201, "POST", "/api/instances", map[string]any{"name": "bobbox", "distro": "debian"})
	admin.want(201, "POST", "/api/instances", map[string]any{"name": "web", "distro": "debian"})

	// Le propriétaire prend un snapshot ; les autres utilisateurs ne le voient pas.
	var sn struct {
		Ref, Instance, Kind, Note string
		UsedBy                    []string
	}
	json.Unmarshal(bob.want(201, "POST", "/api/instances/bobbox/snapshots", map[string]string{"note": "base"}), &sn)
	if sn.Instance != "bobbox" || sn.Kind != "manual" || sn.Note != "base" || !strings.HasPrefix(sn.Ref, "laboxpilot-snap/bobbox:") {
		t.Fatalf("snapshot = %+v", sn)
	}
	adminSnap := struct{ Ref string }{}
	json.Unmarshal(admin.want(201, "POST", "/api/instances/web/snapshots", map[string]string{}), &adminSnap)
	bob.want(404, "POST", "/api/instances/web/snapshots", map[string]string{})
	var resp snapshotsResponse
	json.Unmarshal(bob.want(200, "GET", "/api/snapshots", nil), &resp)
	if len(resp.Snapshots) != 1 || resp.Snapshots[0].Ref != sn.Ref || resp.Max != 5 {
		t.Fatalf("bob voit : %+v", resp)
	}
	json.Unmarshal(admin.want(200, "GET", "/api/snapshots", nil), &resp)
	if len(resp.Snapshots) != 2 {
		t.Fatalf("admin voit : %+v", resp)
	}

	// Restauration : recréation depuis le snapshot, snapshot auto de l'état courant.
	var v instanceView
	json.Unmarshal(bob.want(200, "POST", "/api/instances/bobbox/restore", map[string]string{"ref": sn.Ref}), &v)
	if v.Image != sn.Ref || v.Status != "running" {
		t.Fatalf("après restauration : %+v", v)
	}
	bob.want(400, "POST", "/api/instances/bobbox/restore", map[string]string{"ref": adminSnap.Ref})
	json.Unmarshal(bob.want(200, "GET", "/api/instances/bobbox/snapshots", nil), &resp)
	if len(resp.Snapshots) != 2 || resp.Snapshots[0].Kind != "auto" || resp.Snapshots[0].Size != 4096 {
		t.Fatalf("liste : %+v", resp)
	}

	// Clonage : depuis son snapshot oui, depuis celui d'un autre non.
	json.Unmarshal(bob.want(201, "POST", "/api/instances", map[string]any{"name": "clone", "snapshot": sn.Ref}), &v)
	if v.Image != sn.Ref || v.Distro != "debian" || v.Owner == "" {
		t.Fatalf("clone : %+v", v)
	}
	bob.want(404, "POST", "/api/instances", map[string]any{"name": "vol", "snapshot": adminSnap.Ref})

	// Suppression : refusée tant qu'une instance tourne dessus ; snapshot d'un autre : 404.
	q := "/api/snapshots?ref=" + url.QueryEscape(sn.Ref)
	bob.want(400, "DELETE", q, nil)
	bob.want(404, "DELETE", "/api/snapshots?ref="+url.QueryEscape(adminSnap.Ref), nil)
	bob.want(204, "DELETE", "/api/instances/clone", nil)
	bob.want(204, "DELETE", "/api/instances/bobbox", nil) // sans purge : snapshots gardés
	json.Unmarshal(bob.want(200, "GET", "/api/snapshots", nil), &resp)
	if len(resp.Snapshots) != 2 {
		t.Fatalf("snapshots d'une instance supprimée : %+v", resp)
	}
	bob.want(204, "DELETE", q, nil)
}
