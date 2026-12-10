package instances

import (
	"context"
	"slices"
	"strings"

	"github.com/vLab-BZH/laboxpilot/internal/docker"
)

// fakeImages : magasin d'images en mémoire (snapshots).
type fakeImages struct {
	imgs      []docker.Image
	commitErr error
	clock     int64
}

func (f *fakeEngine) Commit(_ context.Context, c, repo, tag string, labels map[string]string) (string, error) {
	f.rec("commit " + c + " " + repo + ":" + tag)
	if f.commitErr != nil {
		return "", f.commitErr
	}
	f.clock++
	f.imgs = append(f.imgs, docker.Image{ID: repo + tag, RepoTags: []string{repo + ":" + tag}, Created: 1_700_000_000 + f.clock, Labels: labels})
	return repo + tag, nil
}

func (f *fakeEngine) ListImages(_ context.Context, labels ...string) ([]docker.Image, error) {
	var out []docker.Image
	for _, im := range f.imgs {
		ok := true
		for _, l := range labels {
			k, v, _ := strings.Cut(l, "=")
			if im.Labels[k] != v {
				ok = false
			}
		}
		if ok {
			out = append(out, im)
		}
	}
	return out, nil
}

func (f *fakeEngine) LayerSize(context.Context, string) (int64, error) { return 1 << 20, nil }

func (f *fakeEngine) RemoveImage(_ context.Context, ref string) error {
	f.rec("rmi " + ref)
	f.imgs = slices.DeleteFunc(f.imgs, func(im docker.Image) bool { return slices.Contains(im.RepoTags, ref) })
	return nil
}

// afterCommit vérifie que le premier appel est le snapshot automatique et renvoie la suite.
func afterCommit(t interface{ Fatalf(string, ...any) }, calls []string) []string {
	if len(calls) == 0 || !strings.HasPrefix(calls[0], "commit ") {
		t.Fatalf("snapshot automatique attendu en premier : %v", calls)
		return nil
	}
	return calls[1:]
}
