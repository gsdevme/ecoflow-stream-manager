package publisher

import (
	"time"

	"github.com/gsdevme/ecoflow-stream-manager/internal/homeassistant"
	"github.com/gsdevme/ecoflow-stream-manager/internal/telemetry"
)

// SetBuildState replaces the state document builder, so a test can make it
// fail.
func (s *Service) SetBuildState(f func(*telemetry.Snapshot, time.Time) (homeassistant.Message, error)) {
	s.buildState = f
}
