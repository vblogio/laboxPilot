package web

import (
	"context"
	"net/http"
	"runtime"
	"runtime/debug"
	"time"

	"github.com/vLab-BZH/laboxpilot/internal/instances"
	"github.com/vLab-BZH/laboxpilot/internal/mcp"
)

// aboutResponse : fenêtre « À propos » de l'interface (version, construction, moteur Docker).
type aboutResponse struct {
	Name      string       `json:"name"`
	Version   string       `json:"version"`
	Commit    string       `json:"commit,omitempty"`
	BuildDate string       `json:"buildDate,omitempty"`
	Go        string       `json:"go"`
	Platform  string       `json:"platform"`
	Started   time.Time    `json:"started"`
	Mode      string       `json:"mode"`
	PublicURL string       `json:"publicUrl,omitempty"`
	MCP       []string     `json:"mcpProtocols"`
	Systemctl string       `json:"systemctl"`
	License   string       `json:"license"`
	Source    string       `json:"source"`
	Instances int          `json:"instances"` // instances visibles de l'appelant
	Distros   []string     `json:"distros"`
	Docker    *aboutDocker `json:"docker,omitempty"`
}

type aboutDocker struct {
	Version  string `json:"version,omitempty"`
	OS       string `json:"os,omitempty"`
	Kernel   string `json:"kernel,omitempty"`
	Arch     string `json:"arch,omitempty"`
	Storage  string `json:"storage,omitempty"`
	CPUs     int    `json:"cpus"`
	MemBytes int64  `json:"memBytes"`
}

// SourceURL : dépôt de laBoxPilot.
const SourceURL = "https://gitea.vlab.bzh/vLab-BZH/laboxpilot"

func (s *Server) about(w http.ResponseWriter, r *http.Request) {
	c, ok := s.need(w, r)
	if !ok {
		return
	}
	a := aboutResponse{
		Name: "laBoxPilot", Version: s.Version, Commit: s.Commit, BuildDate: s.BuildDate,
		Go: runtime.Version(), Platform: runtime.GOOS + "/" + runtime.GOARCH, Started: s.Started,
		Mode: s.Mode, PublicURL: s.PublicURL, MCP: mcp.ProtocolVersions(),
		Systemctl: instances.SystemctlName, License: "Apache 2.0", Source: SourceURL,
		Distros: s.Instances.Distros(),
	}
	// Révision du dépôt lue dans le binaire si le build l'a enregistrée (go build depuis un clone).
	if a.Commit == "" {
		if bi, ok := debug.ReadBuildInfo(); ok {
			for _, st := range bi.Settings {
				if st.Key == "vcs.revision" && len(st.Value) >= 7 {
					a.Commit = st.Value[:7]
				}
			}
		}
	}
	for _, i := range s.Instances.List() {
		if c.CanSee(i) {
			a.Instances++
		}
	}
	if s.Metrics != nil {
		ctx, cancel := context.WithTimeout(r.Context(), 5*time.Second)
		defer cancel()
		if hi := s.hostInfo(ctx); hi != nil {
			a.Docker = &aboutDocker{Version: hi.ServerVersion, OS: hi.OperatingSystem, Kernel: hi.KernelVersion,
				Arch: hi.Architecture, Storage: hi.StorageDriver, CPUs: hi.CPUs, MemBytes: hi.MemBytes}
		}
	}
	writeJSON(w, http.StatusOK, a)
}
