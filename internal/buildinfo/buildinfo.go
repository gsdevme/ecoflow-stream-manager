// Package buildinfo holds facts stamped into the binary when it is linked.
// Its only logic normalises the stamped Version once, at package
// initialisation, and it imports nothing, so any package may read it.
package buildinfo

// Version is the release the binary was built from, such as "v0.2.0". The
// linker sets it with
// -ldflags "-X github.com/gsdevme/ecoflow-stream-manager/internal/buildinfo.Version=<v>",
// as make build and the Dockerfile do; an unstamped build (go run, go test,
// a plain go build) reports "dev". An empty stamp (-X …Version=) also reports
// "dev", so readers never see an empty version: cobra would otherwise
// register no --version flag and the log would show version="".
var Version = "dev"

func init() {
	Version = orDev(Version)
}

// orDev returns v, or "dev" when v is empty.
func orDev(v string) string {
	if v == "" {
		return "dev"
	}
	return v
}
