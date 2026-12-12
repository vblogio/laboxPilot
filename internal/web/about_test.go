package web

import (
	"encoding/json"
	"testing"
)

func TestAbout(t *testing.T) {
	ts, s := setup(t)
	s.Metrics = fakeMetrics{}
	s.Commit = "abc1234"
	newClient(t, ts.URL).want(401, "GET", "/api/about", nil)
	admin := newClient(t, ts.URL)
	admin.want(201, "POST", "/auth/local/register", map[string]string{"username": "alice", "name": "Alice", "password": "motdepasse-alice"})
	var a aboutResponse
	json.Unmarshal(admin.want(200, "GET", "/api/about", nil), &a)
	if a.Version != "test" || a.Commit != "abc1234" || a.Go == "" || len(a.MCP) == 0 || a.Docker == nil || a.Docker.CPUs != 8 {
		t.Fatalf("/api/about : %+v", a)
	}
}
